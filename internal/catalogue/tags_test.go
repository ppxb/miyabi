package catalogue

import (
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestNamedMovieTagsDropsUnnamedTagIds(t *testing.T) {
	tags := []domain.Tag{
		{ID: "named", Name: "Named", CategoryID: "category"},
		{ID: "retired"},
	}
	got := namedMovieTags(tags)
	if len(got) != 1 || got[0].ID != "named" {
		t.Fatalf("tags = %#v", got)
	}
}
