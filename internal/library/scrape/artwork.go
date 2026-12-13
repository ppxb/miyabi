package scrape

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"slices"

	"github.com/disintegration/imaging"
	"github.com/ppxb/miyabi/internal/domain"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/tasks"
)

const preferredPosterPixels = 600 * 900

// Keep the oriented pixels and their original bytes together until checkpointing.
type coverSource struct {
	body    []byte
	decoded image.Image
}

func (service *Service) prepareArtwork(ctx context.Context, taskID int, input *Payload) error {
	if input.Artwork == nil {
		cover, selected, err := service.selectCover(ctx, input.Document.Images, input.Document.Zone)
		if (err != nil || !hasPreferredPosterSize(selected)) && ctx.Err() == nil && !slices.ContainsFunc(input.Document.Images, func(image domain.ImageCandidate) bool {
			return image.Provider == "javdb" && (image.Role == "cover" || image.Role == "poster")
		}) {
			fallback, fallbackErr := service.metadata.Fallback(ctx, domain.MovieRef{Code: input.Code})
			if fallbackErr != nil && err != nil {
				return errors.Join(err, fallbackErr)
			}
			if fallbackErr == nil {
				fallbackCover, fallbackImage, imageErr := service.selectCover(ctx, fallback.Images, fallback.Detail.Zone)
				if imageErr == nil && (err != nil || coverPixels(fallbackImage) > coverPixels(selected)) {
					cover, selected, err = fallbackCover, fallbackImage, nil
					input.Document.Images = append(input.Document.Images, fallback.Images...)
				} else if err != nil {
					return errors.Join(err, imageErr)
				}
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		input.Document.SelectedImage = selected
		if input.Document.FieldSources == nil {
			input.Document.FieldSources = make(map[string]string)
		}
		input.Document.FieldSources["cover"] = selected.Provider
		if err := service.checkpointArtwork(ctx, taskID, input, cover); err != nil {
			return err
		}
	} else if input.PosterVersion != mediaimage.PosterVersion {
		if input.Document.SelectedImage.Role == "poster" {
			input.PosterVersion = mediaimage.PosterVersion
			return nil
		}
		if err := service.checkpointArtwork(ctx, taskID, input, nil); err != nil {
			return err
		}
	}
	return nil
}

// Protect newly written images until their recovery checkpoint is durable.
// Cache maintenance retains artwork referenced by every unfinished scrape task.
func (service *Service) checkpointArtwork(ctx context.Context, taskID int, input *Payload, cover *coverSource) error {
	if err := service.images.RLockArtwork(ctx); err != nil {
		return err
	}
	defer service.images.RUnlockArtwork()
	var artwork mediaimage.Artwork
	var err error
	if input.Artwork == nil {
		if input.Document.SelectedImage.Role == "poster" {
			artwork, err = service.images.FromDecodedPoster(cover.decoded, cover.body)
		} else {
			artwork, err = service.images.FromDecodedCover(cover.decoded, coverLayout(input.Document.SelectedImage, input.Document.Zone))
		}
	} else {
		artwork, err = service.images.RecropPoster(*input.Artwork, coverLayout(input.Document.SelectedImage, input.Document.Zone))
	}
	if err != nil {
		return err
	}
	input.Artwork = &artwork
	input.PosterVersion = mediaimage.PosterVersion
	encoded, err := tasks.EncodePayload(input)
	if err != nil {
		return err
	}
	return service.db.Task.UpdateOneID(taskID).SetPayload(encoded).Exec(ctx)
}

// imageHeaderer is implemented by metadata services that can fetch a
// candidate's leading bytes before the full image.
type imageHeaderer interface {
	ImageHeader(context.Context, domain.ImageCandidate) (domain.Media, bool, error)
}

// coverHeader resolves the bytes needed to read a candidate's dimensions.
// complete reports that media is the whole image; a prefix too short to decode
// falls back to the full download so the optimization never rejects a usable
// candidate.
func (service *Service) coverHeader(ctx context.Context, candidate domain.ImageCandidate) (domain.Media, image.Config, bool, error) {
	media, complete, err := service.coverMedia(ctx, candidate)
	if err != nil {
		return domain.Media{}, image.Config{}, false, err
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(media.Body))
	if err == nil || complete {
		return media, config, complete, err
	}
	media, err = service.metadata.Image(ctx, candidate)
	if err != nil {
		return domain.Media{}, image.Config{}, false, err
	}
	config, _, err = image.DecodeConfig(bytes.NewReader(media.Body))
	return media, config, true, err
}

func (service *Service) coverMedia(ctx context.Context, candidate domain.ImageCandidate) (domain.Media, bool, error) {
	if source, ok := service.metadata.(imageHeaderer); ok {
		return source.ImageHeader(ctx, candidate)
	}
	media, err := service.metadata.Image(ctx, candidate)
	return media, true, err
}

// selectCover returns the first candidate in priority order that is large
// enough for a poster, and otherwise the best usable candidate. Header
// dimensions decide which candidates are worth decoding; the decoded size
// (EXIF orientation applied) decides the comparison and the recorded
// dimensions. Failed or corrupt images do not discard other confirmed
// candidates for the same film.
func (service *Service) selectCover(ctx context.Context, candidates []domain.ImageCandidate, zone domain.Zone) (*coverSource, domain.ImageCandidate, error) {
	var best *coverSource
	var selected domain.ImageCandidate
	var failures []error
	bestPixels := 0
	bestAuthored := false
	for _, fallback := range []bool{false, true} {
		for i, candidate := range candidates {
			if (candidate.Provider == "javdb") != fallback {
				continue
			}
			if candidate.Role != "cover" && candidate.Role != "poster" {
				continue
			}
			media, config, complete, err := service.coverHeader(ctx, candidate)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 80_000_000 {
				failures = append(failures, fmt.Errorf("invalid image dimensions"))
				continue
			}
			candidate.Layout = coverLayout(candidate, zone)
			candidate.Width, candidate.Height = config.Width, config.Height
			pixels, authored, prefer := coverScore(candidate, fallback, bestPixels, bestAuthored)
			if !prefer {
				continue
			}
			if !complete {
				media, err = service.metadata.Image(ctx, candidate)
				if err != nil {
					failures = append(failures, err)
					continue
				}
			}
			decoded, err := imaging.Decode(bytes.NewReader(media.Body), imaging.AutoOrientation(true))
			if err != nil {
				failures = append(failures, err)
				continue
			}
			candidate.Width, candidate.Height = decoded.Bounds().Dx(), decoded.Bounds().Dy()
			pixels, authored, prefer = coverScore(candidate, fallback, bestPixels, bestAuthored)
			if !prefer {
				continue
			}
			best = &coverSource{body: media.Body, decoded: decoded}
			selected, bestPixels, bestAuthored = candidate, pixels, authored
			// A pending poster can still win the authored-poster preference, so
			// only stop early once no such candidate remains in this pass.
			if hasPreferredPosterSize(selected) && (fallback || !hasLaterPoster(candidates[i+1:], fallback)) {
				return best, selected, nil
			}
		}
		if hasPreferredPosterSize(selected) {
			return best, selected, nil
		}
	}
	if best != nil {
		return best, selected, nil
	}
	return nil, selected, domain.E(domain.KindUpstream, "所有封面候选均不可用", errors.Join(failures...))
}

// coverScore ranks a candidate by effective pixels. The primary pass prefers
// an authored poster over ordinary covers; the javdb pass only takes a
// candidate with more pixels than the best primary one.
func coverScore(candidate domain.ImageCandidate, fallback bool, bestPixels int, bestAuthored bool) (int, bool, bool) {
	pixels := coverPixels(candidate)
	authored := candidate.Role == "poster" && candidate.Width < candidate.Height && hasPreferredPosterSize(candidate)
	prefer := pixels > bestPixels
	if !fallback && authored != bestAuthored {
		prefer = authored
	}
	return pixels, authored, prefer
}

// hasLaterPoster reports whether the current pass still has a poster candidate
// that could beat the selected cover on the authored-poster preference.
func hasLaterPoster(candidates []domain.ImageCandidate, fallback bool) bool {
	for _, candidate := range candidates {
		if (candidate.Provider == "javdb") == fallback && candidate.Role == "poster" {
			return true
		}
	}
	return false
}

func coverPixels(candidate domain.ImageCandidate) int {
	if candidate.Role == "poster" {
		return candidate.Width * candidate.Height
	}
	width, height := mediaimage.PosterSize(candidate.Width, candidate.Height, candidate.Layout)
	return width * height
}

func hasPreferredPosterSize(candidate domain.ImageCandidate) bool {
	if candidate.Role == "poster" {
		return candidate.Width >= 600 && candidate.Height >= 900
	}
	return coverPixels(candidate) >= preferredPosterPixels
}

// Source-declared layouts take priority over category defaults. Dimensions are
// checked by the image pipeline, so portrait covers never lose their left half.
func coverLayout(candidate domain.ImageCandidate, zone domain.Zone) domain.CoverLayout {
	if candidate.Layout != "" {
		return candidate.Layout
	}
	if zone == domain.ZoneCensored {
		return domain.CoverJacket
	}
	return domain.CoverSingle
}
