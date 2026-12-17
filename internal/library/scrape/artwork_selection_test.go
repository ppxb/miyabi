package scrape

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/tasks"
)

type artworkSource map[string][]byte

func (artworkSource) Resolve(context.Context, domain.MovieRef) (domain.MovieMetadata, error) {
	panic("metadata should not be queried")
}

type upgradeSource struct {
	artworkSource
	result domain.MovieMetadata
	err    error
	calls  int
}

func (s *upgradeSource) Fallback(context.Context, domain.MovieRef) (domain.MovieMetadata, error) {
	s.calls++
	return s.result, s.err
}

func TestLowResolutionUpgradeKeepsUsableArtworkAndCheckpointsLayout(t *testing.T) {
	encode := func(width, height int) []byte {
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
			t.Fatal(err)
		}
		return buffer.Bytes()
	}
	for _, tc := range []struct {
		name, primary, upgrade, selected string
		failure                          error
		calls                            int
	}{
		{"sharper fallback", "small", "large", "javdb", nil, 1},
		{"worse fallback", "medium", "small", "fanza", nil, 1},
		{"equal fallback", "medium", "medium", "fanza", nil, 1},
		{"unavailable fallback", "small", "large", "fanza", errors.New("unavailable"), 1},
		{"corrupt fallback", "small", "corrupt", "fanza", nil, 1},
		{"unusable primary", "corrupt", "large", "javdb", nil, 1},
		{"adequate official", "large", "large", "fanza", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := database.Open(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			cache, err := mediaimage.NewCache(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			source := &upgradeSource{artworkSource: artworkSource{"small": encode(60, 40), "medium": encode(300, 200), "large": encode(1200, 1800), "corrupt": []byte("invalid image")}, err: tc.failure,
				result: domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{Sources: []domain.SourceID{{Provider: "javdb", ID: "confirmed"}}}, Zone: domain.ZoneCensored},
					Images: []domain.ImageCandidate{{Provider: "javdb", URL: tc.upgrade, Role: "cover"}}}}
			service := &Service{db: store.Client, images: cache, metadata: source}
			job := store.Client.Task.Create().SetType("scrape").SaveX(t.Context())
			input := Payload{Document: nfo.Movie{Zone: domain.ZoneCensored, Images: []domain.ImageCandidate{{Provider: "fanza", URL: tc.primary, Role: "cover"}}}}
			if err := service.prepareArtwork(t.Context(), job.ID, &input); err != nil {
				t.Fatal(err)
			}
			if input.Document.SelectedImage.Provider != tc.selected || source.calls != tc.calls {
				t.Fatalf("selection=%+v calls=%d", input.Document.SelectedImage, source.calls)
			}
			selected := input.Document.SelectedImage
			poster, err := cache.ReadURL(input.Artwork.Poster)
			if err != nil {
				t.Fatal(err)
			}
			config, _, err := image.DecodeConfig(bytes.NewReader(poster))
			width, height := mediaimage.PosterSize(selected.Width, selected.Height, selected.Layout)
			if err != nil || config.Width != width || config.Height != height {
				t.Fatalf("poster resolution changed: %+v, want %dx%d: %v", config, width, height, err)
			}
			saved, err := tasks.DecodePayload[Payload](store.Client.Task.GetX(t.Context(), job.ID).Payload)
			if err != nil || saved.Document.SelectedImage.Layout != domain.CoverJacket || saved.PosterVersion != mediaimage.PosterVersion {
				t.Fatalf("checkpoint=%+v %v", saved, err)
			}
			if err := service.prepareArtwork(t.Context(), job.ID, &saved); err != nil || source.calls != tc.calls {
				t.Fatalf("retry repeated upgrade: calls=%d err=%v", source.calls, err)
			}
		})
	}
}

func TestAuthoredPosterSelectionAndOriginalDimensions(t *testing.T) {
	images := artworkSource{}
	for name, size := range map[string]image.Point{
		"poster": {X: 600, Y: 1000}, "short": {X: 600, Y: 700}, "narrow": {X: 500, Y: 1200},
		"large": {X: 1200, Y: 1800}, "small": {X: 60, Y: 90},
	} {
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, image.NewRGBA(image.Rectangle{Max: size})); err != nil {
			t.Fatal(err)
		}
		images[name] = buffer.Bytes()
	}
	service := &Service{metadata: images}
	for _, tc := range []struct{ poster, cover, provider, want string }{
		{"poster", "large", "fanza", "poster"},
		{"poster", "large", "javdb", "poster"},
		{"short", "large", "javdb", "large"},
		{"narrow", "large", "javdb", "large"},
		{"short", "small", "javdb", "short"},
	} {
		candidates := []domain.ImageCandidate{
			{Provider: "fanza", URL: tc.poster, Role: "poster"},
			{Provider: tc.provider, URL: tc.cover, Role: "cover"},
		}
		_, selected, err := service.selectCover(t.Context(), candidates, domain.ZoneCensored)
		if err != nil || selected.URL != tc.want {
			t.Fatalf("selection %+v: %+v, %v", tc, selected, err)
		}
	}
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cache, err := mediaimage.NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service.db, service.images = store.Client, cache
	job := store.Client.Task.Create().SetType("scrape").SaveX(t.Context())
	input := Payload{Document: nfo.Movie{Images: []domain.ImageCandidate{{Provider: "fanza", URL: "poster", Role: "poster"}}}}
	if err := service.prepareArtwork(t.Context(), job.ID, &input); err != nil {
		t.Fatal(err)
	}
	poster, err := cache.ReadURL(input.Artwork.Poster)
	if err != nil {
		t.Fatal(err)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(poster))
	if err != nil || config.Width != 600 || config.Height != 1000 {
		t.Fatalf("authored poster was cropped or resized: %+v, %v", config, err)
	}
}

func TestCoverLayoutUsesExplicitSourceBeforeCategory(t *testing.T) {
	for _, tc := range []struct {
		zone       domain.Zone
		hint, want domain.CoverLayout
	}{
		{domain.ZoneCensored, "", domain.CoverJacket},
		{domain.ZoneCensored, domain.CoverSingle, domain.CoverSingle},
		{domain.ZoneFC2, "", domain.CoverSingle},
		{domain.ZoneUncensored, "", domain.CoverSingle},
		{domain.ZoneWestern, "", domain.CoverSingle},
		{domain.ZoneUnknown, "", domain.CoverSingle},
		{domain.ZoneUnknown, domain.CoverJacket, domain.CoverJacket},
	} {
		if got := coverLayout(domain.ImageCandidate{Layout: tc.hint}, tc.zone); got != tc.want {
			t.Errorf("layout=%s want=%s", got, tc.want)
		}
	}
}
func (artworkSource) Fallback(context.Context, domain.MovieRef) (domain.MovieMetadata, error) {
	panic("fallback should not be queried")
}
func (s artworkSource) Image(_ context.Context, candidate domain.ImageCandidate) (domain.Media, error) {
	return domain.Media{Body: s[candidate.URL]}, nil
}

func TestArtworkSelectionRejectsCorruptLargerImageAndUsesEffectivePixels(t *testing.T) {
	encode := func(w, h int) []byte {
		t.Helper()
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		return buffer.Bytes()
	}
	good := encode(120, 180)
	corrupt := encode(1200, 1800)[:33] // Valid dimensions, truncated pixels.
	service := &Service{metadata: artworkSource{"bad": corrupt, "small": encode(24, 16), "wide": encode(1200, 60), "good": good,
		"official": encode(600, 900), "large": encode(1200, 1800)}}
	var candidates []domain.ImageCandidate
	for _, url := range []string{"bad", "small", "wide", "good"} {
		candidates = append(candidates, domain.ImageCandidate{Provider: "fixture", URL: url, Role: "cover"})
	}
	cover, selected, err := service.selectCover(t.Context(), candidates, domain.ZoneUnknown)
	if err != nil || selected.URL != "good" || !bytes.Equal(cover.body, good) || cover.decoded.Bounds().Size() != image.Pt(120, 180) {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	// A sufficient primary image needs no extra fallback download.
	candidates = []domain.ImageCandidate{{Provider: "javdb", URL: "large", Role: "cover"}, {Provider: "fanza", URL: "official", Role: "cover"}}
	_, selected, err = service.selectCover(t.Context(), candidates, domain.ZoneUnknown)
	if err != nil || selected.Provider != "fanza" {
		t.Fatalf("fallback overrode primary: %+v %v", selected, err)
	}
	candidates[1].URL = "small"
	_, selected, err = service.selectCover(t.Context(), candidates, domain.ZoneUnknown)
	if err != nil || selected.Provider != "javdb" {
		t.Fatalf("low-resolution primary prevented sharper fallback: %+v %v", selected, err)
	}
	candidates[0].URL, candidates[1].URL = "bad", "small"
	_, selected, err = service.selectCover(t.Context(), candidates, domain.ZoneUnknown)
	if err != nil || selected.Provider != "fanza" {
		t.Fatalf("unavailable upgrade discarded usable original: %+v %v", selected, err)
	}
}

type countingArtworkSource struct {
	artworkSource
	fetched []string
}

func (s *countingArtworkSource) Image(_ context.Context, candidate domain.ImageCandidate) (domain.Media, error) {
	s.fetched = append(s.fetched, candidate.URL)
	return s.artworkSource.Image(context.Background(), candidate)
}

// Once a candidate is large enough for a poster, later candidates are not
// downloaded, including the javdb fallback pass.
func TestCoverSelectionStopsAtFirstPreferredCandidate(t *testing.T) {
	encode := func(width, height int) []byte {
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
			t.Fatal(err)
		}
		return buffer.Bytes()
	}
	source := &countingArtworkSource{artworkSource: artworkSource{
		"official": encode(600, 900),
		"larger":   encode(1200, 1800),
		"fallback": encode(1200, 1800),
	}}
	service := &Service{metadata: source}
	candidates := []domain.ImageCandidate{
		{Provider: "fanza", URL: "official", Role: "cover"},
		{Provider: "duga", URL: "larger", Role: "cover"},
		{Provider: "javdb", URL: "fallback", Role: "cover"},
	}
	_, selected, err := service.selectCover(t.Context(), candidates, domain.ZoneUnknown)
	if err != nil || selected.URL != "official" {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	if !slices.Equal(source.fetched, []string{"official"}) {
		t.Fatalf("fetched = %v, want only the first preferred candidate", source.fetched)
	}
}

// A later poster still wins the authored-poster preference even when an earlier
// cover already meets the preferred size.
func TestCoverSelectionKeepsAuthoredPosterAfterPreferredCover(t *testing.T) {
	encode := func(width, height int) []byte {
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
			t.Fatal(err)
		}
		return buffer.Bytes()
	}
	source := &countingArtworkSource{artworkSource: artworkSource{
		"cover":  encode(600, 900),
		"poster": encode(600, 1000),
	}}
	service := &Service{metadata: source}
	candidates := []domain.ImageCandidate{
		{Provider: "fanza", URL: "cover", Role: "cover"},
		{Provider: "fanza", URL: "poster", Role: "poster"},
	}
	_, selected, err := service.selectCover(t.Context(), candidates, domain.ZoneUnknown)
	if err != nil || selected.URL != "poster" {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	if !slices.Equal(source.fetched, []string{"cover", "poster"}) {
		t.Fatalf("fetched = %v", source.fetched)
	}
}

// The javdb fallback pass also stops at its first preferred candidate.
func TestCoverSelectionStopsWithinFallbackPass(t *testing.T) {
	encode := func(width, height int) []byte {
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
			t.Fatal(err)
		}
		return buffer.Bytes()
	}
	source := &countingArtworkSource{artworkSource: artworkSource{
		"first":  encode(600, 900),
		"second": encode(1200, 1800),
	}}
	service := &Service{metadata: source}
	candidates := []domain.ImageCandidate{
		{Provider: "javdb", URL: "first", Role: "cover"},
		{Provider: "javdb", URL: "second", Role: "cover"},
	}
	_, selected, err := service.selectCover(t.Context(), candidates, domain.ZoneUnknown)
	if err != nil || selected.URL != "first" {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	if !slices.Equal(source.fetched, []string{"first"}) {
		t.Fatalf("fetched = %v", source.fetched)
	}
}

// Header dimensions ignore EXIF rotation; the decoded orientation decides
// whether a cover really meets the preferred size.
func TestCoverSelectionUsesDecodedOrientation(t *testing.T) {
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1200, 1800))); err != nil {
		t.Fatal(err)
	}
	rotated := jpegWithOrientation(t, 700, 900, 6) // Displays as 900x700 landscape.
	source := &countingArtworkSource{artworkSource: artworkSource{
		"rotated": rotated,
		"upgrade": buffer.Bytes(),
	}}
	service := &Service{metadata: source}
	candidates := []domain.ImageCandidate{
		{Provider: "fanza", URL: "rotated", Role: "cover"},
		{Provider: "javdb", URL: "upgrade", Role: "cover"},
	}
	_, selected, err := service.selectCover(t.Context(), candidates, domain.ZoneUnknown)
	if err != nil || selected.Provider != "javdb" || selected.Width != 1200 || selected.Height != 1800 {
		t.Fatalf("selection: %+v %v", selected, err)
	}
}

func TestRotatedJPEGArtworkAndThumbnail(t *testing.T) {
	original := jpegWithOrientation(t, 80, 160, 6)
	cache, err := mediaimage.NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{metadata: artworkSource{"poster": original}}
	cover, _, err := service.selectCover(t.Context(), []domain.ImageCandidate{
		{URL: "poster", Role: "poster"},
	}, domain.ZoneUnknown)
	if err != nil {
		t.Fatal(err)
	}
	artwork, err := cache.FromDecodedPoster(cover.decoded, cover.body)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := cache.ReadURL(artwork.Poster)
	if err != nil || artwork.Poster != artwork.Fanart || !bytes.Equal(saved, original) {
		t.Fatalf("authored JPEG changed: %v", err)
	}
	body, resized, ok := mediaimage.Thumbnail(original, 100)
	config, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || !resized || !ok || config.Width != 100 || config.Height != 50 {
		t.Fatalf("EXIF thumbnail: %+v, resized=%v ok=%v err=%v", config, resized, ok, err)
	}
}

// jpegWithOrientation encodes a JPEG and splices an EXIF APP1 segment carrying
// only the orientation tag.
func jpegWithOrientation(t *testing.T, width, height, orientation int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatal(err)
	}
	exif := []byte{'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 0x2A, 0, 8, 0, 0, 0, 1, 0,
		0x12, 0x01, 3, 0, 1, 0, 0, 0, byte(orientation), 0, 0, 0, 0, 0, 0, 0}
	size := len(exif) + 2
	segment := []byte{0xFF, 0xE1, byte(size >> 8), byte(size)}
	body := buffer.Bytes()
	result := make([]byte, 0, len(body)+len(segment))
	result = append(result, body[:2]...)
	result = append(result, segment...)
	result = append(result, exif...)
	return append(result, body[2:]...)
}

func TestAuthoredPosterDoesNotRunCropOnPolicyChange(t *testing.T) {
	service := &Service{}
	input := Payload{Document: nfo.Movie{SelectedImage: domain.ImageCandidate{Role: "poster"}}, Artwork: &mediaimage.Artwork{Poster: "original"}}
	if err := service.prepareArtwork(t.Context(), 0, &input); err != nil {
		t.Fatal(err)
	}
	if input.Artwork.Poster != "original" || input.PosterVersion != mediaimage.PosterVersion {
		t.Fatalf("authored poster changed: %+v", input)
	}
}

type headerArtworkSource struct {
	artworkSource
	prefix  map[string]int
	probed  []string
	fetched []string
}

func (s *headerArtworkSource) ImageHeader(_ context.Context, candidate domain.ImageCandidate) (domain.Media, bool, error) {
	s.probed = append(s.probed, candidate.URL)
	body := s.artworkSource[candidate.URL]
	if limit := s.prefix[candidate.URL]; limit > 0 && limit < len(body) {
		return domain.Media{Body: body[:limit]}, false, nil
	}
	return domain.Media{Body: body}, true, nil
}

func (s *headerArtworkSource) Image(ctx context.Context, candidate domain.ImageCandidate) (domain.Media, error) {
	s.fetched = append(s.fetched, candidate.URL)
	return s.artworkSource.Image(ctx, candidate)
}

func artworkPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// Candidates whose probed header cannot win are not downloaded in full; the
// selected candidate pays for the complete payload.
func TestCoverSelectionProbesDimensionsBeforeFullDownload(t *testing.T) {
	source := &headerArtworkSource{
		artworkSource: artworkSource{
			"cover":  artworkPNG(t, 1200, 1800),
			"small":  artworkPNG(t, 300, 450),
			"poster": artworkPNG(t, 600, 1000),
		},
		prefix: map[string]int{"cover": 33, "small": 33, "poster": 33},
	}
	service := &Service{metadata: source}
	cover, selected, err := service.selectCover(t.Context(), []domain.ImageCandidate{
		{Provider: "fanza", URL: "cover", Role: "cover"},
		{Provider: "fanza", URL: "small", Role: "cover"},
		{Provider: "fanza", URL: "poster", Role: "poster"},
	}, domain.ZoneUnknown)
	if err != nil || selected.URL != "poster" || !bytes.Equal(cover.body, source.artworkSource["poster"]) || cover.decoded.Bounds().Size() != image.Pt(600, 1000) {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	if !slices.Equal(source.probed, []string{"cover", "small", "poster"}) {
		t.Fatalf("probed = %v", source.probed)
	}
	if !slices.Equal(source.fetched, []string{"cover", "poster"}) {
		t.Fatalf("fetched = %v, want only candidates worth decoding", source.fetched)
	}
}

// A complete header needs no second download.
func TestCoverSelectionUsesCompleteHeaderWithoutRedownload(t *testing.T) {
	source := &headerArtworkSource{artworkSource: artworkSource{"cover": artworkPNG(t, 600, 900)}}
	service := &Service{metadata: source}
	cover, selected, err := service.selectCover(t.Context(), []domain.ImageCandidate{
		{Provider: "fanza", URL: "cover", Role: "cover"},
	}, domain.ZoneUnknown)
	if err != nil || selected.URL != "cover" || !bytes.Equal(cover.body, source.artworkSource["cover"]) {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	if !slices.Equal(source.probed, []string{"cover"}) || len(source.fetched) != 0 {
		t.Fatalf("probed=%v fetched=%v", source.probed, source.fetched)
	}
}

// A prefix that ends before the dimension header falls back to the full image
// instead of rejecting a usable candidate.
func TestCoverSelectionFallsBackWhenHeaderIsIncomplete(t *testing.T) {
	full := artworkPNG(t, 1200, 1800)
	source := &headerArtworkSource{
		artworkSource: artworkSource{"opaque": full},
		prefix:        map[string]int{"opaque": 8},
	}
	service := &Service{metadata: source}
	cover, selected, err := service.selectCover(t.Context(), []domain.ImageCandidate{
		{Provider: "fanza", URL: "opaque", Role: "cover"},
	}, domain.ZoneUnknown)
	if err != nil || selected.URL != "opaque" || !bytes.Equal(cover.body, full) {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	if !slices.Equal(source.fetched, []string{"opaque"}) {
		t.Fatalf("fetched = %v, want one full download", source.fetched)
	}
}

func TestLocalImportedArtworkDoesNotRecropPosterOnPolicyChange(t *testing.T) {
	service := &Service{}
	input := Payload{
		Document: nfo.Movie{SelectedImage: domain.ImageCandidate{Role: ""}},
		Artwork:  &mediaimage.Artwork{Poster: "local-poster", Fanart: "local-fanart", Thumbnail: "local-thumbnail"},
	}
	if err := service.prepareArtwork(t.Context(), 0, &input); err != nil {
		t.Fatal(err)
	}
	if input.Artwork.Poster != "local-poster" || input.PosterVersion != mediaimage.PosterVersion {
		t.Fatalf("local artwork changed: %+v", input)
	}
}
