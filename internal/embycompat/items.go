package embycompat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actorimage"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/watchhistory"
	"github.com/ppxb/miyabi/internal/library"
)

type imageSet struct {
	primary  string
	thumb    string
	backdrop string
}

func makeImageSet(cover, poster, fanart string) imageSet {
	return imageSet{
		primary:  firstNonEmpty(poster, cover, fanart),
		thumb:    firstNonEmpty(cover, poster, fanart),
		backdrop: firstNonEmpty(fanart, cover, poster),
	}
}

func (images imageSet) tags() (map[string]string, []string) {
	tags := map[string]string{}
	backdrops := []string{}
	if images.primary != "" {
		tags["Primary"] = imageTag(images.primary)
	}
	if images.thumb != "" {
		tags["Thumb"] = imageTag(images.thumb)
	}
	if images.backdrop != "" {
		tag := imageTag(images.backdrop)
		tags["Backdrop"] = tag
		backdrops = append(backdrops, tag)
	}
	return tags, backdrops
}

func (images imageSet) source(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "primary", "poster", "banner", "logo", "art":
		return images.primary
	case "backdrop":
		return images.backdrop
	case "thumb":
		return images.thumb
	default:
		return images.primary
	}
}

func imageTag(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:8])
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

const actorIDPrefix = "miyabi-actor-"

func actorPersonID(profileID int) string {
	return actorIDPrefix + strconv.Itoa(profileID)
}

func parseActorPersonID(id string) (int, bool) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(id), actorIDPrefix)
	if !ok {
		return 0, false
	}
	profileID, err := strconv.Atoi(raw)
	if err != nil || profileID <= 0 {
		return 0, false
	}
	return profileID, true
}

func actorAvatarTag(profileID int, updated time.Time, source string) string {
	return imageTag(fmt.Sprintf("actor:%d:%d:%s", profileID, updated.UnixNano(), source))
}

type actorProfileInfo struct {
	id        int
	name      string
	avatarTag string
}

type actorLookup struct {
	bySource map[[2]string]actorProfileInfo
	byName   map[string]actorProfileInfo
}

func (lookup *actorLookup) find(provider, sourceID, name string) (actorProfileInfo, bool) {
	if lookup == nil {
		return actorProfileInfo{}, false
	}
	if info, ok := lookup.bySource[[2]string{provider, sourceID}]; ok {
		return info, true
	}
	if normalized := domain.NormalizeActorName(name); normalized != "" {
		info, ok := lookup.byName[normalized]
		return info, ok
	}
	return actorProfileInfo{}, false
}

type actorRef struct {
	provider string
	id       string
	name     string
}

type actorAvatarState struct {
	available bool
	tag       string
}

func (s *Service) actorAvatarStates(ctx context.Context, profiles map[int]*ent.ActorProfile) (map[int]actorAvatarState, error) {
	states := make(map[int]actorAvatarState, len(profiles))
	var needImages []int
	for id, profile := range profiles {
		if avatar := strings.TrimSpace(valueOrEmpty(profile.Avatar)); avatar != "" {
			states[id] = actorAvatarState{available: true, tag: actorAvatarTag(id, profile.UpdatedAt, avatar)}
		} else {
			needImages = append(needImages, id)
		}
	}
	if len(needImages) == 0 {
		return states, nil
	}
	images, err := s.db.ActorImage.Query().
		Where(
			actorimage.HasActorWith(actorprofile.IDIn(needImages...)),
			actorimage.Or(actorimage.ProviderEQ("gfriends"), actorimage.RoleEQ("avatar")),
		).
		WithActor(func(query *ent.ActorProfileQuery) {
			query.Select(actorprofile.FieldID)
		}).
		Order(ent.Desc(actorimage.FieldUpdatedAt), ent.Desc(actorimage.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, image := range images {
		if image.Edges.Actor == nil {
			continue
		}
		id := image.Edges.Actor.ID
		if _, exists := states[id]; exists {
			continue
		}
		states[id] = actorAvatarState{
			available: true,
			tag:       actorAvatarTag(id, image.UpdatedAt, image.URL),
		}
	}
	return states, nil
}

func (s *Service) movieActorLookups(ctx context.Context, movieIDs []int) (map[int]*actorLookup, error) {
	result := make(map[int]*actorLookup, len(movieIDs))
	if len(movieIDs) == 0 {
		return result, nil
	}
	records, err := s.db.Movie.Query().
		Where(movie.IDIn(movieIDs...)).
		Select(movie.FieldID).
		WithActors(func(query *ent.ActorQuery) {
			query.WithProfile()
		}).
		All(ctx)
	if err != nil {
		return nil, err
	}
	profiles := map[int]*ent.ActorProfile{}
	for _, record := range records {
		for _, row := range record.Edges.Actors {
			if row.Edges.Profile != nil {
				profiles[row.Edges.Profile.ID] = row.Edges.Profile
			}
		}
	}
	avatarStates, err := s.actorAvatarStates(ctx, profiles)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		lookup := &actorLookup{
			bySource: map[[2]string]actorProfileInfo{},
			byName:   map[string]actorProfileInfo{},
		}
		for _, row := range record.Edges.Actors {
			profile := row.Edges.Profile
			if profile == nil {
				continue
			}
			info := actorProfileInfo{id: profile.ID, name: profile.Name}
			if state := avatarStates[profile.ID]; state.available {
				info.avatarTag = state.tag
			}
			lookup.bySource[[2]string{row.Provider, row.SourceID}] = info
			for _, name := range []string{profile.Name, row.Name} {
				if normalized := domain.NormalizeActorName(name); normalized != "" {
					lookup.byName[normalized] = info
				}
			}
		}
		result[record.ID] = lookup
	}
	return result, nil
}

func buildPeople(director string, actors []actorRef, lookup *actorLookup) []Person {
	people := make([]Person, 0, len(actors)+1)
	if name := strings.TrimSpace(director); name != "" {
		people = append(people, Person{Name: name, Type: "Director"})
	}
	seenIDs := map[string]bool{}
	seenNames := map[string]bool{}
	for _, actor := range actors {
		name := strings.TrimSpace(actor.name)
		info, linked := lookup.find(actor.provider, actor.id, actor.name)
		if linked {
			id := actorPersonID(info.id)
			if seenIDs[id] {
				continue
			}
			seenIDs[id] = true
			if canonical := strings.TrimSpace(info.name); canonical != "" {
				name = canonical
			}
			if name == "" {
				continue
			}
			person := Person{Id: id, Name: name, Type: "Actor"}
			if info.avatarTag != "" {
				person.PrimaryImageTag = info.avatarTag
			}
			people = append(people, person)
			continue
		}
		if name == "" {
			continue
		}
		key := domain.NormalizeActorName(name)
		if key == "" {
			key = name
		}
		if seenNames[key] {
			continue
		}
		seenNames[key] = true
		people = append(people, Person{Name: name, Type: "Actor"})
	}
	return people
}

func parsePersonIDs(raw []string) (ids []int, provided bool) {
	seen := map[int]bool{}
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			provided = true
			profileID, ok := parseActorPersonID(part)
			if !ok || seen[profileID] {
				continue
			}
			seen[profileID] = true
			ids = append(ids, profileID)
		}
	}
	return ids, provided
}

func (s *Service) resolveProfileIDs(ctx context.Context, ids []int) []int {
	if s.actors == nil {
		return ids
	}
	seen := make(map[int]bool, len(ids))
	result := make([]int, 0, len(ids))
	for _, id := range ids {
		canonical := id
		if detail, err := s.actors.Detail(ctx, id); err == nil {
			if parsed, convErr := strconv.Atoi(strings.TrimSpace(detail.Key)); convErr == nil && parsed > 0 {
				canonical = parsed
			}
		}
		if !seen[canonical] {
			seen[canonical] = true
			result = append(result, canonical)
		}
	}
	return result
}

type watchState struct {
	position  float64
	duration  float64
	watchedAt time.Time
}

func (s *Service) watchStates(ctx context.Context, ids []int) (map[int]watchState, error) {
	result := make(map[int]watchState, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	records, err := s.db.WatchHistory.Query().
		Where(watchhistory.MovieIDIn(ids...)).
		Select(watchhistory.FieldMovieID, watchhistory.FieldPosition, watchhistory.FieldDuration, watchhistory.FieldWatchedAt).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		result[record.MovieID] = watchState{
			position:  record.Position,
			duration:  record.Duration,
			watchedAt: record.WatchedAt,
		}
	}
	return result, nil
}

func watchData(state watchState, movieID int) UserItemData {
	played := state.duration > 0 && state.position/state.duration >= finishedRatio
	data := UserItemData{
		PlaybackPositionTicks: int64(math.Round(state.position * ticksPerSecond)),
		Played:                played,
		Key:                   strconv.Itoa(movieID),
	}
	if state.duration > 0 {
		data.PlayedPercentage = math.Round(min(state.position/state.duration, 1) * 10000 / 100)
	}
	if played {
		data.PlayCount = 1
		data.PlayedPercentage = 100
	}
	if !state.watchedAt.IsZero() {
		data.LastPlayedDate = state.watchedAt.UTC().Format(embyDateLayout)
	}
	return data
}

func premiereDate(raw string) (string, int) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0
	}
	for _, layout := range []string{time.DateOnly, time.RFC3339} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.UTC().Format(embyDateLayout), parsed.Year()
		}
	}
	if len(raw) >= 4 {
		if year, err := strconv.Atoi(raw[:4]); err == nil {
			return raw, year
		}
	}
	return raw, 0
}

func durationTicks(minutes int) int64 {
	if minutes <= 0 {
		return 0
	}
	return int64(minutes) * 60 * ticksPerSecond
}

func (s *Service) buildItem(
	id int,
	code, title, overview, releaseDate string,
	duration int,
	rating float64,
	people []Person,
	studio string,
	seriesName string,
	genres []string,
	images imageSet,
	data UserItemData,
) Item {
	name := strings.TrimSpace(title)
	if name == "" {
		name = code
	}
	sortName := strings.TrimSpace(code)
	if sortName == "" {
		sortName = name
	}
	premiere, year := premiereDate(releaseDate)
	tags, backdrops := images.tags()
	item := Item{
		Name:              name,
		Id:                strconv.Itoa(id),
		ServerId:          s.serverID,
		Type:              "Movie",
		MediaType:         "Video",
		IsFolder:          false,
		SortName:          sortName,
		Overview:          overview,
		PremiereDate:      premiere,
		ProductionYear:    year,
		RunTimeTicks:      durationTicks(duration),
		CommunityRating:   rating,
		Genres:            genres,
		People:            people,
		SeriesName:        seriesName,
		ImageTags:         tags,
		BackdropImageTags: backdrops,
		UserData:          data,
	}
	if studio != "" {
		item.Studios = []NamedItem{{Name: studio}}
	}
	return item
}

func (s *Service) listItem(movie library.Movie, state watchState, lookup *actorLookup) Item {
	images := makeImageSet(valueOrEmpty(movie.Cover), valueOrEmpty(movie.Poster), movie.Fanart)
	actors := make([]actorRef, 0, len(movie.Actors))
	for _, person := range movie.Actors {
		actors = append(actors, actorRef{provider: person.Provider, id: person.ID, name: person.Name})
	}
	director := ""
	if movie.Director != nil {
		director = movie.Director.Name
	}
	people := buildPeople(director, actors, lookup)
	genres := make([]string, 0, len(movie.Tags))
	for _, tag := range movie.Tags {
		if name := strings.TrimSpace(tag.Name); name != "" {
			genres = append(genres, name)
		}
	}
	studio, series := "", ""
	if movie.Maker != nil {
		studio = strings.TrimSpace(movie.Maker.Name)
	}
	if movie.Series != nil {
		series = strings.TrimSpace(movie.Series.Name)
	}
	return s.buildItem(
		movie.ID, movie.Code, movie.Title, "", movie.ReleaseDate, movie.Duration, movie.Rating,
		people, studio, series, genres, images, watchData(state, movie.ID),
	)
}

func (s *Service) detailItem(detail library.MovieDetail, images imageSet, state watchState, lookup *actorLookup) Item {
	actors := make([]actorRef, 0, len(detail.Actors))
	for _, person := range detail.Actors {
		actors = append(actors, actorRef{provider: person.Provider, id: person.ID, name: person.Name})
	}
	director := ""
	if detail.Director != nil {
		director = detail.Director.Name
	}
	people := buildPeople(director, actors, lookup)
	genres := make([]string, 0, len(detail.Tags))
	for _, tag := range detail.Tags {
		if name := strings.TrimSpace(tag.Name); name != "" {
			genres = append(genres, name)
		}
	}
	studio, series := "", ""
	if detail.Maker != nil {
		studio = strings.TrimSpace(detail.Maker.Name)
	}
	if detail.Series != nil {
		series = strings.TrimSpace(detail.Series.Name)
	}
	return s.buildItem(
		detail.LibraryID, detail.Code, detail.Title, detail.Plot, detail.ReleaseDate,
		detail.Duration, detail.Rating, people, studio, series, genres, images,
		watchData(state, detail.LibraryID),
	)
}

func (s *Service) ensureMovieScope(ctx context.Context, movieID int) error {
	scope, err := s.library.FileScope(ctx)
	if err != nil {
		return err
	}
	exists, err := s.db.Movie.Query().
		Where(movie.IDEQ(movieID), movie.HasFilesWith(scope)).
		Exist(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return domain.E(domain.KindNotFound, "影片不存在", nil)
	}
	return nil
}

func (s *Service) movieImages(ctx context.Context, movieID int) (imageSet, error) {
	record, err := s.db.Movie.Query().
		Where(movie.IDEQ(movieID)).
		Select(movie.FieldCover, movie.FieldPoster, movie.FieldFanarts).
		Only(ctx)
	if err != nil {
		return imageSet{}, err
	}
	fanart := ""
	if len(record.Fanarts) > 0 {
		fanart = record.Fanarts[0]
	}
	return makeImageSet(valueOrEmpty(record.Cover), valueOrEmpty(record.Poster), fanart), nil
}

func (s *Service) movieDuration(ctx context.Context, movieID int) (int, error) {
	record, err := s.db.Movie.Query().
		Where(movie.IDEQ(movieID)).
		Select(movie.FieldDuration).
		Only(ctx)
	if err != nil {
		return 0, err
	}
	return domain.ValueOrZero(record.Duration), nil
}

func (s *Service) viewItem() Item {
	return Item{
		Name:              "影片",
		Id:                LibraryViewID,
		ServerId:          s.serverID,
		Type:              "CollectionFolder",
		IsFolder:          true,
		CollectionType:    "movies",
		ImageTags:         map[string]string{},
		BackdropImageTags: []string{},
	}
}

func (s *Service) Views() ItemQueryResult {
	return ItemQueryResult{
		Items:            []Item{s.viewItem()},
		TotalRecordCount: 1,
	}
}

func includesMovieType(types []string) bool {
	if len(types) == 0 {
		return true
	}
	for _, entry := range types {
		for _, itemType := range strings.Split(entry, ",") {
			switch strings.ToLower(strings.TrimSpace(itemType)) {
			case "", "all", "movie", "video":
				return true
			}
		}
	}
	return false
}

func sortFromEmby(sortBy string) string {
	first, _, _ := strings.Cut(sortBy, ",")
	switch strings.ToLower(strings.TrimSpace(first)) {
	case "premieredate", "productionyear":
		return "release"
	case "communityrating", "criticrating":
		return "rating"
	default:
		return "recent"
	}
}

func (s *Service) browseWindow(ctx context.Context, filter library.BrowseFilter, start, limit int) ([]library.Movie, int, error) {
	if start%limit == 0 {
		filter.Page = start/limit + 1
		filter.Limit = limit
		result, err := s.library.BrowseMovies(ctx, filter)
		if err != nil {
			return nil, 0, err
		}
		if start >= result.Total {
			return nil, result.Total, nil
		}
		return result.Movies, result.Total, nil
	}
	const pageSize = 100
	offset := start % pageSize
	firstPage := start/pageSize + 1
	collected := make([]library.Movie, 0, offset+limit)
	total := 0
	for page := firstPage; ; page++ {
		filter.Page = page
		filter.Limit = pageSize
		result, err := s.library.BrowseMovies(ctx, filter)
		if err != nil {
			return nil, 0, err
		}
		total = result.Total
		if start >= total {
			return nil, total, nil
		}
		collected = append(collected, result.Movies...)
		if len(collected) >= offset+limit || len(result.Movies) < pageSize || page*pageSize >= total {
			break
		}
	}
	if offset > len(collected) {
		offset = len(collected)
	}
	end := min(offset+limit, len(collected))
	return collected[offset:end], total, nil
}

func (s *Service) Items(ctx context.Context, query ItemsQuery) (ItemQueryResult, error) {
	start := max(query.StartIndex, 0)
	if query.ParentID != "" && query.ParentID != LibraryViewID {
		return ItemQueryResult{Items: []Item{}, StartIndex: start}, nil
	}
	if !includesMovieType(query.IncludeItemTypes) {
		return ItemQueryResult{Items: []Item{}, StartIndex: start}, nil
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}
	var profileIDs []int
	if ids, provided := parsePersonIDs(query.PersonIDs); provided {
		profileIDs = s.resolveProfileIDs(ctx, ids)
		if len(profileIDs) == 0 {
			return ItemQueryResult{Items: []Item{}, StartIndex: start}, nil
		}
	}
	movies, total, err := s.browseWindow(ctx, library.BrowseFilter{
		Query:           strings.TrimSpace(query.SearchTerm),
		Sort:            sortFromEmby(query.SortBy),
		ActorProfileIDs: profileIDs,
	}, start, limit)
	if err != nil {
		return ItemQueryResult{}, err
	}
	ids := make([]int, len(movies))
	for index, entry := range movies {
		ids[index] = entry.ID
	}
	states, err := s.watchStates(ctx, ids)
	if err != nil {
		return ItemQueryResult{}, err
	}
	lookups, err := s.movieActorLookups(ctx, ids)
	if err != nil {
		return ItemQueryResult{}, err
	}
	items := make([]Item, 0, len(movies))
	for _, entry := range movies {
		items = append(items, s.listItem(entry, states[entry.ID], lookups[entry.ID]))
	}
	return ItemQueryResult{Items: items, TotalRecordCount: total, StartIndex: start}, nil
}

func (s *Service) Latest(ctx context.Context, limit int) ([]Item, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	result, err := s.library.BrowseMovies(ctx, library.BrowseFilter{Sort: "recent", Page: 1, Limit: limit})
	if err != nil {
		return nil, err
	}
	ids := make([]int, len(result.Movies))
	for index, entry := range result.Movies {
		ids[index] = entry.ID
	}
	states, err := s.watchStates(ctx, ids)
	if err != nil {
		return nil, err
	}
	lookups, err := s.movieActorLookups(ctx, ids)
	if err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(result.Movies))
	for _, entry := range result.Movies {
		items = append(items, s.listItem(entry, states[entry.ID], lookups[entry.ID]))
	}
	return items, nil
}

func (s *Service) Item(ctx context.Context, id string) (Item, error) {
	if id == LibraryViewID {
		return s.viewItem(), nil
	}
	if _, ok := parseActorPersonID(id); ok {
		return s.Person(ctx, id)
	}
	movieID, err := strconv.Atoi(id)
	if err != nil || movieID <= 0 {
		return Item{}, domain.E(domain.KindNotFound, "影片不存在", nil)
	}
	detail, err := s.library.Movie(ctx, movieID)
	if err != nil {
		return Item{}, err
	}
	images, err := s.movieImages(ctx, movieID)
	if err != nil {
		return Item{}, err
	}
	states, err := s.watchStates(ctx, []int{movieID})
	if err != nil {
		return Item{}, err
	}
	lookups, err := s.movieActorLookups(ctx, []int{movieID})
	if err != nil {
		return Item{}, err
	}
	return s.detailItem(detail, images, states[movieID], lookups[movieID]), nil
}

func (s *Service) Person(ctx context.Context, id string) (Item, error) {
	if _, ok := parseActorPersonID(id); !ok {
		return Item{}, domain.E(domain.KindNotFound, "演员不存在", nil)
	}
	return s.personItem(ctx, id)
}

func canonicalActorID(detail actors.Detail, fallback int) int {
	if parsed, err := strconv.Atoi(strings.TrimSpace(detail.Key)); err == nil && parsed > 0 {
		return parsed
	}
	return fallback
}

func (s *Service) personItem(ctx context.Context, id string) (Item, error) {
	profileID, ok := parseActorPersonID(id)
	if !ok {
		return Item{}, domain.E(domain.KindNotFound, "演员不存在", nil)
	}
	detail, err := s.actors.Detail(ctx, profileID)
	if err != nil {
		return Item{}, err
	}
	profileID = canonicalActorID(detail, profileID)
	item := Item{
		Name:              detail.Name,
		Id:                actorPersonID(profileID),
		ServerId:          s.serverID,
		Type:              "Person",
		SortName:          detail.Name,
		Overview:          detail.SummaryText,
		ImageTags:         map[string]string{},
		BackdropImageTags: []string{},
	}
	profile, err := s.db.ActorProfile.Query().
		Where(actorprofile.IDEQ(profileID)).
		Select(actorprofile.FieldID, actorprofile.FieldUpdatedAt, actorprofile.FieldAvatar).
		Only(ctx)
	if err != nil {
		if !ent.IsNotFound(err) {
			return Item{}, err
		}
	} else {
		states, err := s.actorAvatarStates(ctx, map[int]*ent.ActorProfile{profileID: profile})
		if err != nil {
			return Item{}, err
		}
		if state := states[profileID]; state.available {
			item.ImageTags["Primary"] = state.tag
		}
	}
	if detail.Birthday != "" {
		item.PremiereDate, item.ProductionYear = premiereDate(detail.Birthday)
	}
	return item, nil
}

func (s *Service) Resume(ctx context.Context, start, limit int) (ItemQueryResult, error) {
	start = max(start, 0)
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	scope, err := s.library.FileScope(ctx)
	if err != nil {
		return ItemQueryResult{}, err
	}
	records, err := s.db.WatchHistory.Query().
		Where(
			watchhistory.HasMovieWith(movie.HasFilesWith(scope)),
			watchhistory.PositionGT(0),
			watchhistory.DurationGT(0),
		).
		Order(ent.Desc(watchhistory.FieldWatchedAt), ent.Desc(watchhistory.FieldID)).
		All(ctx)
	if err != nil {
		return ItemQueryResult{}, err
	}
	ids := make([]int, 0, len(records))
	for _, record := range records {
		if record.Position/record.Duration >= finishedRatio {
			continue
		}
		ids = append(ids, record.MovieID)
	}
	total := len(ids)
	if start >= total {
		return ItemQueryResult{Items: []Item{}, TotalRecordCount: total, StartIndex: start}, nil
	}
	end := min(start+limit, total)
	items := make([]Item, 0, end-start)
	for _, movieID := range ids[start:end] {
		item, err := s.Item(ctx, strconv.Itoa(movieID))
		if err != nil {
			if domain.IsKind(err, domain.KindNotFound) {
				continue
			}
			return ItemQueryResult{}, err
		}
		items = append(items, item)
	}
	return ItemQueryResult{Items: items, TotalRecordCount: total, StartIndex: start}, nil
}

func (s *Service) Image(ctx context.Context, id, imageType string) ([]byte, error) {
	if _, ok := parseActorPersonID(id); ok {
		return s.actorImage(ctx, id)
	}
	movieID, err := strconv.Atoi(strings.TrimSpace(id))
	if err != nil || movieID <= 0 {
		return nil, domain.E(domain.KindNotFound, "图片不存在", nil)
	}
	if err := s.ensureMovieScope(ctx, movieID); err != nil {
		return nil, err
	}
	images, err := s.movieImages(ctx, movieID)
	if err != nil {
		return nil, err
	}
	source := images.source(imageType)
	if source == "" {
		return nil, domain.E(domain.KindNotFound, "图片不存在", nil)
	}
	body, err := s.artwork.ReadURL(source)
	if err != nil {
		return nil, domain.E(domain.KindNotFound, "图片不存在", err)
	}
	return body, nil
}

func (s *Service) PersonImage(ctx context.Context, id, _ string) ([]byte, error) {
	if _, ok := parseActorPersonID(id); !ok {
		return nil, domain.E(domain.KindNotFound, "演员头像不存在", nil)
	}
	return s.actorImage(ctx, id)
}

func (s *Service) actorImage(ctx context.Context, id string) ([]byte, error) {
	profileID, ok := parseActorPersonID(id)
	if !ok {
		return nil, domain.E(domain.KindNotFound, "演员头像不存在", nil)
	}
	detail, err := s.actors.Detail(ctx, profileID)
	if err != nil {
		return nil, err
	}
	canonical := canonicalActorID(detail, profileID)
	media, found, err := s.actors.Avatar(ctx, canonical)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, domain.E(domain.KindNotFound, "演员头像不存在", nil)
	}
	return media.Body, nil
}
