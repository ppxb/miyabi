package actors

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/htmlx"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
)

// AVActress adapts avactress.net actress profiles and their paginated works
// lists. It is the primary filmography source because its pagination stays
// reachable without Cloudflare challenges.
type AVActress struct {
	http  *netx.Client
	base  string
	pages sourceWorkCache
}

func NewAVActress(proxy *netx.ProxyManager) *AVActress {
	return &AVActress{
		http: newActorSourceClient(proxy, "avactress"),
		base: "https://avactress.net/",
	}
}

func (*AVActress) Name() string { return "avactress" }

func (a *AVActress) Lookup(ctx context.Context, name string) (*Profile, error) {
	id, err := a.searchActor(ctx, name)
	if err != nil {
		return nil, err
	}
	body, err := fetchActorSourceHTML(ctx, a.http, a.base+"actress/"+id+"/")
	if err != nil {
		return nil, err
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	profile, err := parseAVActressProfile(doc, id, a.base)
	if err != nil {
		return nil, err
	}
	label := profile.Name
	if len(profile.Aliases) > 0 {
		label += "（" + strings.Join(profile.Aliases, "、") + "）"
	}
	if !actorNameMatches(label, name) {
		return nil, ErrProviderNotFound
	}
	return profile, nil
}

var (
	avActressActorPath = regexp.MustCompile(`^/actress/(\d+)/?$`)
	avActressWorkPath  = regexp.MustCompile(`^/work/(?:[^/]+/)?([^/]+)/?$`)
	avActressCup       = regexp.MustCompile(`(\d+)\s*cm.*?([A-Z])\s*カップ`)
	avActressTotalPage = regexp.MustCompile(`(\d+)\s*件\s*/\s*(\d+)\s*ページ目`)
	avActressTotalSpec = regexp.MustCompile(`出演作品\s*(\d+)\s*件`)
)

func avActressActorHrefID(href string) string {
	if href == "" {
		return ""
	}
	path := href
	if parsed, err := url.Parse(href); err == nil {
		path = parsed.Path
	}
	if m := avActressActorPath.FindStringSubmatch(path); m != nil {
		return m[1]
	}
	return ""
}

func avActressWorkHrefContentID(href string) string {
	if href == "" {
		return ""
	}
	path := href
	if parsed, err := url.Parse(href); err == nil {
		path = parsed.Path
	}
	if m := avActressWorkPath.FindStringSubmatch(path); m != nil {
		return m[1]
	}
	return ""
}

func (a *AVActress) searchActor(ctx context.Context, name string) (string, error) {
	body, err := fetchActorSourceHTML(ctx, a.http, a.base+"search/?q="+url.QueryEscape(name))
	if err != nil {
		return "", err
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	if htmlx.First(doc, func(n *html.Node) bool {
		return n.Data == "form" && htmlx.HasClass(n, "search")
	}) == nil && htmlx.First(doc, func(n *html.Node) bool {
		return n.Data == "ol" && htmlx.HasClass(n, "roster")
	}) == nil {
		return "", fmt.Errorf("avactress search for %q returned an unrecognized page", name)
	}
	var candidates []string
	seen := make(map[string]bool)
	for _, link := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "a" && htmlx.HasClass(n, "roster-link")
	}) {
		id := avActressActorHrefID(htmlx.Attr(link, "href"))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		label := ""
		if node := htmlx.First(link, func(n *html.Node) bool {
			return n.Data == "span" && htmlx.HasClass(n, "roster-name")
		}); node != nil {
			label = htmlx.Text(node)
		} else {
			label = htmlx.Text(link)
		}
		if actorNameMatches(label, name) {
			return id, nil
		}
		candidates = append(candidates, id)
	}
	// The search index can resolve an alias to a single different stage name;
	// Lookup verifies the alias on the profile page.
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	return "", ErrProviderNotFound
}

func parseAVActressProfile(doc *html.Node, id, base string) (*Profile, error) {
	nameNode := htmlx.First(doc, func(n *html.Node) bool {
		return n.Data == "h1" && htmlx.HasClass(n, "page-h")
	})
	fullName := strings.TrimSpace(htmlx.Text(nameNode))
	if fullName == "" {
		return nil, fmt.Errorf("avactress actress page %s has no name", id)
	}
	primary, aliases := domain.SplitActorName(fullName)
	p := &Profile{
		Name:      primary,
		Aliases:   append([]string(nil), aliases...),
		SourceID:  id,
		SourceURL: base + "actress/" + id + "/",
	}
	if aliasNode := htmlx.First(doc, func(n *html.Node) bool {
		return n.Data == "p" && htmlx.HasClass(n, "profile-alias")
	}); aliasNode != nil {
		text := htmlx.Text(aliasNode)
		_, value, ok := strings.Cut(text, ":")
		if !ok {
			_, value, ok = strings.Cut(text, "：")
		}
		if ok {
			for _, alias := range strings.FieldsFunc(value, func(r rune) bool {
				return r == '、' || r == ',' || r == '，'
			}) {
				alias = strings.TrimSpace(alias)
				if alias != "" && domain.NormalizeActorName(alias) != domain.NormalizeActorName(p.Name) {
					p.Aliases = append(p.Aliases, alias)
				}
			}
		}
	}
	if face := htmlx.First(doc, func(n *html.Node) bool {
		return n.Data == "div" && htmlx.HasClass(n, "profile-face")
	}); face != nil {
		if img := htmlx.Tag(face, "img"); img != nil {
			if avatar := htmlx.Absolute(base, htmlx.Attr(img, "src")); !isPlaceholderAvatarURL(avatar) {
				p.Avatar = avatar
			}
		}
	}
	if spec := htmlx.First(doc, func(n *html.Node) bool {
		return n.Data == "dl" && htmlx.HasClass(n, "spec")
	}); spec != nil {
		var bust, waist, hip int
		for _, row := range htmlx.Nodes(spec, func(n *html.Node) bool { return n.Data == "div" }) {
			dt := htmlx.Tag(row, "dt")
			dd := htmlx.Tag(row, "dd")
			if dt == nil || dd == nil {
				continue
			}
			label, value := htmlx.Text(dt), htmlx.Text(dd)
			switch label {
			case "バスト":
				if m := avActressCup.FindStringSubmatch(value); m != nil {
					bust = htmlx.Integer(m[1])
					p.CupSize = m[2]
				} else {
					bust = htmlx.Integer(value)
				}
			case "ウエスト":
				waist = htmlx.Integer(value)
			case "ヒップ":
				hip = htmlx.Integer(value)
			case "身長":
				p.Height = htmlx.Integer(value)
			case "趣味":
				p.Hobby = value
			}
		}
		if bust > 0 && waist > 0 && hip > 0 {
			p.Measurements = fmt.Sprintf("B:%d / W:%d / H:%d", bust, waist, hip)
		}
	}
	return p, nil
}

func (a *AVActress) Works(ctx context.Context, req WorksRequest, page, limit int) (*WorksPage, error) {
	offset := (page - 1) * limit
	var firstErr error
	if isNumericID(req.FanzaID) {
		works, total, err := a.worksFromID(ctx, req.FanzaID, offset, limit)
		if err == nil {
			return &WorksPage{Works: works, Total: total}, nil
		}
		if !errors.Is(err, ErrProviderNotFound) {
			firstErr = err
		}
	}
	id, err := a.resolveSearchID(ctx, req.Names)
	if err != nil {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, err
	}
	works, total, err := a.worksFromID(ctx, id, offset, limit)
	if err != nil {
		return nil, err
	}
	return &WorksPage{Works: works, Total: total}, nil
}

func (a *AVActress) resolveSearchID(ctx context.Context, names []string) (string, error) {
	var lastErr error
	for _, name := range names {
		profile, err := a.Lookup(ctx, name)
		if err == nil && profile != nil && profile.SourceID != "" {
			return profile.SourceID, nil
		}
		if err != nil && !errors.Is(err, ErrProviderNotFound) {
			lastErr = err
		}
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", ErrProviderNotFound
}

const avActressWorksPageSize = 30

func (a *AVActress) worksFromID(ctx context.Context, id string, offset, limit int) ([]Work, int, error) {
	return sliceWorksPage(offset, limit, avActressWorksPageSize, func(sourcePage int) (sourceWorkPage, error) {
		key := id + ":" + strconv.Itoa(sourcePage)
		if cached, ok := a.pages.get(key); ok {
			return cached, nil
		}
		target := a.base + "actress/" + id + "/"
		if sourcePage > 1 {
			target += "page/" + strconv.Itoa(sourcePage) + "/"
		}
		body, err := fetchActorSourceHTML(ctx, a.http, target)
		if err != nil {
			return sourceWorkPage{}, err
		}
		doc, err := html.Parse(bytes.NewReader(body))
		if err != nil {
			return sourceWorkPage{}, err
		}
		parsed, err := parseAVActressWorks(doc, a.base, sourcePage)
		if err != nil {
			return sourceWorkPage{}, err
		}
		a.pages.put(key, parsed)
		return parsed, nil
	})
}

func parseAVActressWorks(doc *html.Node, base string, requestedPage int) (sourceWorkPage, error) {
	text := htmlx.Text(doc)
	m := avActressTotalPage.FindStringSubmatch(text)
	if m == nil {
		m = avActressTotalSpec.FindStringSubmatch(text)
	} else if htmlx.Integer(m[2]) != requestedPage {
		return sourceWorkPage{}, fmt.Errorf("avactress returned page %s instead of %d", m[2], requestedPage)
	}
	if m == nil {
		return sourceWorkPage{}, fmt.Errorf("avactress actress page has no works total")
	}
	page := sourceWorkPage{total: htmlx.Integer(m[1])}
	for _, item := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "li" && htmlx.HasClass(n, "wk")
	}) {
		link := htmlx.First(item, func(n *html.Node) bool {
			return n.Data == "a" && avActressWorkHrefContentID(htmlx.Attr(n, "href")) != ""
		})
		if link == nil {
			continue
		}
		href := htmlx.Attr(link, "href")
		contentID := avActressWorkHrefContentID(href)
		title := ""
		if node := htmlx.First(item, func(n *html.Node) bool {
			return n.Data == "span" && htmlx.HasClass(n, "wk-title")
		}); node != nil {
			title = htmlx.Text(node)
		}
		cover := ""
		if img := htmlx.Tag(item, "img"); img != nil {
			cover = avActressCoverURL(base, htmlx.Attr(img, "src"))
		}
		releaseDate := ""
		if t := htmlx.Tag(item, "time"); t != nil {
			releaseDate = htmlx.Attr(t, "datetime")
			if releaseDate == "" {
				releaseDate = strings.TrimSpace(htmlx.Text(t))
			}
		}
		page.works = append(page.works, Work{
			Code:        fanzaCodeFromContentID(contentID),
			Title:       title,
			Cover:       cover,
			ReleaseDate: releaseDate,
			SourceURL:   htmlx.Absolute(base, href),
		})
	}
	return page, nil
}

// avActressCoverURL replaces the site's 147x200 portrait thumbnail with DMM's
// landscape 3:2 package cover so filmography cards match the app's movie cards.
func avActressCoverURL(base, src string) string {
	absolute := htmlx.Absolute(base, src)
	if absolute == "" {
		return ""
	}
	return avActressLandscapeCover(absolute)
}

// avActressLandscapeCover rewrites a DMM package thumbnail from ps.jpg to the
// landscape pl.jpg and requests a 3:2 size. It is idempotent so persisted
// legacy portrait URLs can be normalized on read.
func avActressLandscapeCover(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "dmm.co.jp" && !strings.HasSuffix(host, ".dmm.co.jp") {
		return raw
	}
	if strings.HasSuffix(parsed.Path, "ps.jpg") {
		parsed.Path = strings.TrimSuffix(parsed.Path, "ps.jpg") + "pl.jpg"
	}
	query := parsed.Query()
	query.Set("w", "600")
	query.Set("h", "400")
	query.Set("t", "margin")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// fanzaCodeFromContentID turns "ofje00688" into "OFJE-688" and "ssis001"
// into "SSIS-001".
func fanzaCodeFromContentID(contentID string) string {
	id := strings.ToLower(strings.TrimSpace(contentID))
	split := len(id)
	for split > 0 && id[split-1] >= '0' && id[split-1] <= '9' {
		split--
	}
	prefix, digits := id[:split], id[split:]
	if prefix == "" || digits == "" {
		return strings.ToUpper(id)
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		digits = "0"
	}
	for len(digits) < 3 {
		digits = "0" + digits
	}
	return strings.ToUpper(prefix) + "-" + digits
}
