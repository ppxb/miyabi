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
