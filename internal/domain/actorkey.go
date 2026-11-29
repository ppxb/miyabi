package domain

import (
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
