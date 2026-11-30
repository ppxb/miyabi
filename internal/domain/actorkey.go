package domain

import (
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NormalizeActorName lowercases and removes all whitespace so provider-specific
// spellings of the same actor collapse to one identity.
func NormalizeActorName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, name)
}

// actorIDNamespaces maps providers that share one actor id space. FANZA and
// r18.dev both use DMM actress ids, so the same id names the same person.
var actorIDNamespaces = map[string]string{
	"fanza":  "dmm",
	"r18dev": "dmm",
}

// ActorIDProviders lists the providers whose ids can bridge actor profiles.
func ActorIDProviders() []string {
	return slices.Sorted(maps.Keys(actorIDNamespaces))
}

// SharedActorID returns the namespace-qualified id that links one actor across
// providers. It returns "" when the provider has no shared namespace, the id is
// not numeric, or the actor is a known male performer: r18.dev lists actresses
// only, so a numeric match with a male performer is coincidental.
func SharedActorID(provider, sourceID string, male bool) string {
	namespace, ok := actorIDNamespaces[provider]
	if !ok || sourceID == "" || male {
		return ""
	}
	for _, r := range sourceID {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return namespace + ":" + sourceID
}

// SplitActorName separates a provider spelling that appends former names in
// parentheses, as in "汐世（有栖花あか）", into the current name and the former
// names. Full-width and half-width parentheses are accepted, and aliases may
// be separated by "、", "," or "，". A spelling without one trailing
// parenthetical returns itself and no aliases.
func SplitActorName(name string) (string, []string) {
	name = strings.TrimSpace(name)
	open := strings.IndexAny(name, "（(")
	if open < 0 {
		return name, nil
	}
	last, width := utf8.DecodeLastRuneInString(name)
	if last != '）' && last != ')' {
		return name, nil
	}
	_, openWidth := utf8.DecodeRuneInString(name[open:])
	primary := strings.TrimSpace(name[:open])
	if primary == "" || open+openWidth > len(name)-width {
		return name, nil
	}
	content := name[open+openWidth : len(name)-width]
	if strings.ContainsAny(content, "（）()") {
		return name, nil
	}
	var aliases []string
	for _, part := range strings.FieldsFunc(content, func(r rune) bool {
		return r == '、' || r == ',' || r == '，'
	}) {
		alias := strings.TrimSpace(part)
		if alias == "" || NormalizeActorName(alias) == NormalizeActorName(primary) {
			continue
		}
		aliases = append(aliases, alias)
	}
	if len(aliases) == 0 {
		return name, nil
	}
	return primary, aliases
}
