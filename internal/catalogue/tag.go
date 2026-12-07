package catalogue

import (
	"context"
	"fmt"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

// Tags returns the JavDB category taxonomy for the category browser.
func (service *Service) Tags(ctx context.Context, zone domain.Zone) ([]domain.TagCategory, error) {
	tagger, ok := service.javdb.(interface {
		Tags(context.Context, domain.Zone) ([]domain.TagCategory, error)
	})
	if !ok {
		return nil, domain.E(domain.KindUnexpected, "JavDB 分类不可用", nil)
	}
	categories, err := service.tags.get(ctx, string(zone), func(ctx context.Context) ([]domain.TagCategory, time.Duration, error) {
		categories, err := tagger.Tags(ctx, zone)
		return categories, 0, err
	})
	if err != nil {
		return nil, fmt.Errorf("get JavDB tags: %w", err)
	}
	return categories, nil
}
