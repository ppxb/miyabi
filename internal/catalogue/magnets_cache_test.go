package catalogue

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/magnet"
)

func TestMagnetsEmptyResultsExpireAfterEmptyTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := &countingMagnetSource{name: domain.MagnetSourceProjectJav}
		broken := &cacheTestMagnetSource{err: errors.New("source is down")}
		service := &Service{
			javdb:      &stubProviderWithMagnets{},
			aggregator: magnet.NewAggregator([]magnet.Source{source, broken}, 0),
			magnets:    newResponseCache[[]domain.Magnet](magnetsCacheSize, magnetsCacheTTL),
		}

		for range 2 {
			magnets, err := service.magnetsByCode(t.Context(), "SSIS-001", "javdb-1")
			if err != nil || len(magnets) != 0 {
				t.Fatalf("empty lookup = %+v, err = %v", magnets, err)
			}
		}
		if calls := source.calls.Load(); calls != 1 {
			t.Fatalf("empty result was not cached, calls = %d", calls)
		}

		time.Sleep(magnetsEmptyTTL + time.Second)
		if _, err := service.magnetsByCode(t.Context(), "SSIS-001", "javdb-1"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if calls := source.calls.Load(); calls != 2 {
			t.Fatalf("empty result outlived magnetsEmptyTTL, calls = %d", calls)
		}
		if _, err := service.magnetsByCode(t.Context(), "SSIS-001", "javdb-1"); err != nil {
			t.Fatal(err)
		}
		if calls := source.calls.Load(); calls != 2 {
			t.Fatalf("refreshed empty result was reloaded, calls = %d", calls)
		}
	})
}

type cacheTestMagnetSource struct {
	calls   atomic.Int32
	magnets []domain.Magnet
	err     error
}

func (*cacheTestMagnetSource) Name() string { return domain.MagnetSourceProjectJav }

func (s *cacheTestMagnetSource) Find(context.Context, domain.MovieRef) ([]domain.Magnet, error) {
	s.calls.Add(1)
	return s.magnets, s.err
}

func TestMagnetsTotallyFailedLookupsAreNotCached(t *testing.T) {
	source := &cacheTestMagnetSource{err: errors.New("source is down")}
	service := &Service{
		javdb:      &stubProviderWithMagnets{},
		aggregator: magnet.NewAggregator([]magnet.Source{source}, 0),
		magnets:    newResponseCache[[]domain.Magnet](magnetsCacheSize, magnetsCacheTTL),
	}

	for range 2 {
		if _, err := service.magnetsByCode(t.Context(), "SSIS-001", "javdb-1"); err == nil {
			t.Fatal("expected an error when every source failed")
		}
	}
	if calls := source.calls.Load(); calls != 2 {
		t.Fatalf("failed lookup was cached, calls = %d", calls)
	}
	if len(service.magnets.entries) != 0 {
		t.Fatalf("failed lookup was stored, entries = %d", len(service.magnets.entries))
	}
}

func TestMagnetsBlockedLookupDoesNotCacheOrReplaceResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := &cacheTestMagnetSource{err: domain.Blocked("challenge")}
		service := &Service{
			aggregator: magnet.NewAggregator([]magnet.Source{source}, 0),
			magnets:    newResponseCache[[]domain.Magnet](magnetsCacheSize, magnetsCacheTTL),
		}
		lookup := func() ([]domain.Magnet, error) {
			return service.magnetsByCode(t.Context(), "SSIS-001", "javdb-1")
		}
		if _, err := lookup(); !errors.Is(err, domain.ErrBlocked) {
			t.Fatalf("expected a blocked lookup, got %v", err)
		}
		source.err = nil
		source.magnets = []domain.Magnet{{Hash: "good"}}
		if got, err := lookup(); err != nil || len(got) != 1 || got[0].Hash != "good" {
			t.Fatalf("retry after block = %v, %v", got, err)
		}

		source.err = domain.Blocked("challenge")
		source.magnets = nil
		time.Sleep(magnetsCacheTTL + time.Second)
		_, _ = lookup()
		synctest.Wait()
		if got, err := lookup(); err != nil || len(got) != 1 || got[0].Hash != "good" || source.calls.Load() != 3 {
			t.Fatalf("after blocked refresh = %v, %v, calls = %d", got, err, source.calls.Load())
		}
	})
}
