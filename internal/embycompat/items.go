package embycompat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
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

func (s *Service) listItem(movie library.Movie, state watchState) Item {
	images := makeImageSet(valueOrEmpty(movie.Cover), valueOrEmpty(movie.Poster), movie.Fanart)
	people := make([]Person, 0, len(movie.Actors)+1)
	if movie.Director != nil && strings.TrimSpace(movie.Director.Name) != "" {
		people = append(people, Person{Name: movie.Director.Name, Type: "Director"})
	}
	for _, actor := range movie.Actors {
		if name := strings.TrimSpace(actor.Name); name != "" {
			people = append(people, Person{Name: name, Type: "Actor"})
		}
	}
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

func (s *Service) detailItem(detail library.MovieDetail, images imageSet, state watchState) Item {
	people := make([]Person, 0, len(detail.Actors)+1)
	if detail.Director != nil && strings.TrimSpace(detail.Director.Name) != "" {
		people = append(people, Person{Name: detail.Director.Name, Type: "Director"})
	}
	for _, actor := range detail.Actors {
		if name := strings.TrimSpace(actor.Name); name != "" {
			people = append(people, Person{Name: name, Type: "Actor"})
		}
	}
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
	movies, total, err := s.browseWindow(ctx, library.BrowseFilter{
		Query: strings.TrimSpace(query.SearchTerm),
		Sort:  sortFromEmby(query.SortBy),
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
	items := make([]Item, 0, len(movies))
	for _, entry := range movies {
		items = append(items, s.listItem(entry, states[entry.ID]))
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
	items := make([]Item, 0, len(result.Movies))
	for _, entry := range result.Movies {
		items = append(items, s.listItem(entry, states[entry.ID]))
	}
	return items, nil
}

func (s *Service) Item(ctx context.Context, id string) (Item, error) {
	if id == LibraryViewID {
		return s.viewItem(), nil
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
	return s.detailItem(detail, images, states[movieID]), nil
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

func (s *Service) Image(ctx context.Context, movieID int, imageType string) ([]byte, error) {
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
