package metadata

import "github.com/ppxb/miyabi/internal/domain"

// merge combines confirmed results for the same film. No source is privileged:
// single-value fields fill from the first source (in the caller's source order)
// that has a value, and artwork keeps that same order. Actors are unioned across
// providers (deduplicated by name) so every source contributes. Preview galleries
// come from one source because providers mirror the same images under different
// URLs. plotFallback reports whether a provider's plot may only fill in when no
// other source has one.
func merge(results []domain.MovieMetadata, plotFallback func(string) bool) domain.MovieMetadata {
	var result domain.MovieMetadata
	result.Detail.FieldSources = make(map[string]string)
	images := make(map[string]bool)
	actors := make(map[string]int)
	maleActors := make(map[string]bool)
	fallbackPlot, fallbackPlotSource := "", ""
	// Providers mirror the same gallery under different hosts, so a URL-keyed
	// union still repeats every frame once per source. Keep the largest
	// preview gallery from a single source; ties keep the earlier source.
	previewSource := mostCompletePreviewSource(results)
	for index, item := range results {
		for _, image := range item.Images {
			if image.Role == "preview" && index != previewSource {
				continue
			}
			key := image.Role + ":" + image.URL
			if image.URL == "" || images[key] {
				continue
			}
			images[key] = true
			result.Images = append(result.Images, image)
			if image.Role == "preview" {
				thumbnail := image.Thumbnail
				if thumbnail == "" {
					thumbnail = image.URL
				}
				result.Detail.PreviewImages = append(result.Detail.PreviewImages, domain.PreviewImage{Original: image.URL, Thumbnail: thumbnail})
			}
		}
	}
	// Keep the caller's source order; no provider is privileged.
	for _, item := range results {
		m := item.Detail
		if m.Code == "" {
			continue
		}
		provider := m.Sources[0].Provider
		out := &result.Detail
		out.Sources = append(out.Sources, m.Sources...)
		// Related-work panels come from whichever source renders them; JavDB first
		// when present, otherwise a supplementary source such as freejavbt.
		if len(out.ActorMovies) == 0 && len(m.ActorMovies) > 0 {
			out.ActorMovies = m.ActorMovies
		}
		if len(out.RelatedMovies) == 0 && len(m.RelatedMovies) > 0 {
			out.RelatedMovies = m.RelatedMovies
		}
		text := func(name string, dest *string, value string) {
			if *dest == "" && value != "" {
				*dest = value
				out.FieldSources[name] = provider
			}
		}
		text("code", &out.Code, m.Code)
		// Title prefers the Japanese original (OriginTitle) over a localized
		// title, matching the configured "prefer official original" policy.
		if out.Title == "" {
			switch {
			case m.OriginTitle != "":
				out.Title, out.FieldSources["title"] = m.OriginTitle, provider
			case m.Title != "":
				out.Title, out.FieldSources["title"] = m.Title, provider
			}
		}
		text("origin_title", &out.OriginTitle, m.OriginTitle)
		text("release_date", &out.ReleaseDate, m.ReleaseDate)
		text("cover", &out.Cover, m.Cover)
		text("thumbnail", &out.Thumbnail, m.Thumbnail)
		text("preview_video", &out.PreviewVideo, m.PreviewVideo)
		// Synopsis prefers any official source; a PlotFallback source only fills it in.
		if m.Plot != "" {
			if plotFallback(provider) {
				if fallbackPlot == "" {
					fallbackPlot, fallbackPlotSource = m.Plot, provider
				}
			} else if out.Plot == "" {
				out.Plot = m.Plot
				out.FieldSources["plot"] = provider
			}
		}
		if out.Zone == "" || out.Zone == domain.ZoneUnknown {
			out.Zone = m.Zone
		}
		if out.Duration == 0 && m.Duration > 0 {
			out.Duration = m.Duration
			out.FieldSources["duration"] = provider
		}
		if out.Rating == 0 && m.Rating > 0 {
			out.Rating = m.Rating
			out.RatingMax = m.RatingMax
			out.RatingSource = provider
		}
		for _, person := range m.Actors {
			// The cast is maintained for actresses only: drop male performers here
			// so it is the same whether or not avwho confirmed it, but keep their
			// identities so scrapes can mark legacy actor rows as male.
			if person.Gender == "male" {
				key := person.Provider + "\x00" + person.ID + "\x00" + person.Name
				if !maleActors[key] {
					maleActors[key] = true
					result.MaleActors = append(result.MaleActors, person)
				}
				continue
			}
			key := "name:" + domain.NormalizeActorName(person.Name)
			if key == "name:" {
				key = person.Provider + ":" + person.ID
			}
			if index, found := actors[key]; found {
				existing := &out.Actors[index]
				// Avatars are downloaded through the provider that owns the URL, so
				// the source supplying the avatar must also own the merged identity.
				// A shared DMM id bridges actor profiles and follows, so it is never
				// traded for an avatar.
				if existing.Avatar == "" && person.Avatar != "" &&
					domain.SharedActorID(existing.Provider, existing.ID) == "" {
					existing.Avatar = person.Avatar
					existing.Provider = person.Provider
					existing.ID = person.ID
					out.FieldSources["actors"] = person.Provider
				}
				continue
			}
			actors[key] = len(out.Actors)
			out.Actors = append(out.Actors, person)
			if _, ok := out.FieldSources["actors"]; !ok {
				out.FieldSources["actors"] = provider
			}
		}
		if out.Maker == nil && m.Maker != nil {
			out.Maker = m.Maker
			out.FieldSources["maker"] = provider
		}
		if out.Director == nil && m.Director != nil {
			out.Director = m.Director
			out.FieldSources["director"] = provider
		}
		if out.Series == nil && m.Series != nil {
			out.Series = m.Series
			out.FieldSources["series"] = provider
		}
		// Tags come from one source only: the highest-priority source that has
		// them. Sources spell the same tag in their own language, so a union
		// would store it several times; lower sources only fill an empty list.
		if len(out.Tags) == 0 && len(m.Tags) > 0 {
			out.Tags = append(out.Tags, m.Tags...)
			out.FieldSources["tags"] = provider
		}
		for _, magnet := range m.Magnets {
			if magnet.Hash == "" {
				continue
			}
			duplicate := false
			for _, existing := range out.Magnets {
				if existing.Hash == magnet.Hash {
					duplicate = true
					break
				}
			}
			if !duplicate {
				out.Magnets = append(out.Magnets, magnet)
			}
		}
	}
	if result.Detail.Plot == "" && fallbackPlot != "" {
		result.Detail.Plot = fallbackPlot
		result.Detail.FieldSources["plot"] = fallbackPlotSource
	}
	result.Detail.HasPreview = len(result.Detail.PreviewImages) > 0 || result.Detail.PreviewVideo != ""
	return result
}

// mostCompletePreviewSource returns the index of the result with the most
// distinct preview images, preferring earlier results on ties.
func mostCompletePreviewSource(results []domain.MovieMetadata) int {
	best, bestCount := -1, 0
	for index, item := range results {
		seen := make(map[string]bool)
		count := 0
		for _, image := range item.Images {
			if image.Role != "preview" || image.URL == "" || seen[image.URL] {
				continue
			}
			seen[image.URL] = true
			count++
		}
		if count > bestCount {
			best, bestCount = index, count
		}
	}
	return best
}
