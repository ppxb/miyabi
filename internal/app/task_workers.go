package app

import (
	"log/slog"

	"github.com/ppxb/miyabi/internal/tasks"
)

func newTaskPools(service *tasks.Service, logger *slog.Logger) []*tasks.Pool {
	return []*tasks.Pool{
		// One scan worker serializes scans; a large scraping backlog cannot
		// starve directory traversal.
		tasks.NewPool(service.Queue(), service, service.Registry(),
			[]tasks.Kind{tasks.KindScan}, 1, logger),
		// Per-source rate limits and resource keys bound parallel scraping.
		tasks.NewPool(service.Queue(), service, service.Registry(),
			[]tasks.Kind{tasks.KindScrape}, 2, logger),
	}
}
