package scrape

import (
	"context"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
)

type refreshProbeSource struct{ refresh bool }

func (*refreshProbeSource) Fallback(context.Context, domain.MovieRef) (domain.MovieMetadata, error) {
	return domain.MovieMetadata{}, nil
}

func (*refreshProbeSource) Image(context.Context, domain.ImageCandidate) (domain.Media, error) {
	return domain.Media{}, nil
}

func (s *refreshProbeSource) Resolve(_ context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	s.refresh = ref.Refresh
	return domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{
		Code: "ABP-001", Title: "title", Sources: []domain.SourceID{{Provider: "fanza", ID: "ABP-001"}},
	}}}, nil
}

func TestResolveMetadataForwardsRebuildAsRefresh(t *testing.T) {
	for _, rebuild := range []bool{false, true} {
		source := &refreshProbeSource{}
		service := &Service{metadata: source}
		input := &Payload{MetadataPayload: MetadataPayload{Code: "ABP-001", Rebuild: rebuild}}
		if err := service.resolveMetadata(t.Context(), input); err != nil {
			t.Fatal(err)
		}
		if source.refresh != rebuild {
			t.Fatalf("rebuild=%v resolved with refresh=%v", rebuild, source.refresh)
		}
	}
}
