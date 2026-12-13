package offline

import (
	"context"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

type warmStub struct {
	started  chan struct{}
	resolved chan struct{}
}

func (s *warmStub) Resolve(ctx context.Context, _ domain.MovieRef) (domain.MovieMetadata, error) {
	close(s.started)
	<-ctx.Done()
	close(s.resolved)
	return domain.MovieMetadata{}, ctx.Err()
}

func TestWarmMetadataCloseCancelsAndWaits(t *testing.T) {
	stub := &warmStub{started: make(chan struct{}), resolved: make(chan struct{})}
	service := New(nil, nil, nil, nil, nil, stub, 0)
	service.warmMetadata("ABP-001")
	select {
	case <-stub.started:
	case <-time.After(3 * time.Second):
		t.Fatal("metadata warmup did not start")
	}
	service.Close()
	select {
	case <-stub.resolved:
	default:
		t.Fatal("Close returned before the warmup finished")
	}
}

type countingWarmer chan string

func (started countingWarmer) Resolve(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	started <- ref.Code
	<-ctx.Done()
	return domain.MovieMetadata{}, ctx.Err()
}

func TestWarmMetadataLimitsDistinctCodesBeforeStartingWork(t *testing.T) {
	started := make(countingWarmer, 4)
	service := New(nil, nil, nil, nil, nil, started, 0)
	for _, code := range []string{"ABP-001", "abp-001", "ABP-002", "ABP-003"} {
		service.warmMetadata(code)
	}
	service.Close()
	if len(started) != 2 || <-started == <-started {
		t.Fatal("expected exactly two distinct warmups")
	}
}
