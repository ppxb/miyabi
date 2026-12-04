package catalogue

import (
	"slices"

	"github.com/ppxb/miyabi/internal/domain"
)

// namedMovieTags drops retired taxonomy ids that cannot be displayed without
// a name. JavDB detail data supplies tag names directly now.
func namedMovieTags(tags []domain.Tag) []domain.Tag {
	return slices.DeleteFunc(tags, func(tag domain.Tag) bool { return tag.Name == "" })
}
