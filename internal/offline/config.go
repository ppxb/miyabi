package offline

import (
	"context"

	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/magnet"
	"github.com/ppxb/miyabi/internal/settings"
)

func (s *Service) config(ctx context.Context) (download.Config, magnet.Preferences, error) {
	cfg, err := settings.LoadSubscription(ctx, s.database)
	if err != nil {
		return download.Config{}, magnet.Preferences{}, err
	}
	return cfg.Download, cfg.Preferences, nil
}
