package providers

import "github.com/ppxb/miyabi/internal/domain"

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
