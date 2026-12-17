package providers

import (
	"net/http"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/time/rate"
)

func testHTTPClient(httpClient *http.Client) *netx.Client {
	return netx.NewStdWithHTTP(httpClient, providerFetchConfig(rate.NewLimiter(rate.Inf, 1)))
}

func testProviderClient(httpClient *http.Client, base string, hosts ...string) client {
	return newClientWithHTTP(httpClient, base, "", rate.NewLimiter(rate.Inf, 1), hosts...)
}

// previewCandidates returns the image candidates a provider marked as previews.
func previewCandidates(m domain.MovieMetadata) []domain.ImageCandidate {
	var out []domain.ImageCandidate
	for _, image := range m.Images {
		if image.Role == "preview" {
			out = append(out, image)
		}
	}
	return out
}
