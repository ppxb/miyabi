package embycompat

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/library"
	"github.com/ppxb/miyabi/internal/playback"
)

type libraryStub struct {
	movies     []library.Movie
	detail     library.MovieDetail
	lastFilter library.BrowseFilter
}

func (s *libraryStub) BrowseMovies(_ context.Context, filter library.BrowseFilter) (library.Page, error) {
	s.lastFilter = filter
	total := len(s.movies)
	limit := filter.Limit
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	page := filter.Page
	if page < 1 {
		page = 1
	}
	if total == 0 {
		return library.Page{Movies: []library.Movie{}, Total: 0, Page: 1, Limit: limit}, nil
	}
	lastPage := (total + limit - 1) / limit
	if page > lastPage {
		page = lastPage
	}
	start := (page - 1) * limit
	end := min(start+limit, total)
	return library.Page{Movies: append([]library.Movie(nil), s.movies[start:end]...), Total: total, Page: page, Limit: limit}, nil
}
func (s *libraryStub) Movie(context.Context, int) (library.MovieDetail, error) {
	return s.detail, nil
}
func (s *libraryStub) FileScope(context.Context) (predicate.File, error) {
	return file.IDGT(0), nil
}

type playbackStub struct {
	db       *ent.Client
	real     *playback.Service
	file     playback.PrimaryFile
	progress []progressCall
	removed  []int
}

type progressCall struct {
	movieID  int
	fileID   string
	position float64
	duration float64
}

func (s *playbackStub) PrimaryFile(context.Context, int) (playback.PrimaryFile, error) {
	return s.file, nil
}
func (s *playbackStub) SaveProgress(ctx context.Context, movieID int, fileID string, position, duration float64, settings *domain.PlaybackSettings, versions ...domain.PlaybackProgressVersion) error {
	s.progress = append(s.progress, progressCall{movieID: movieID, fileID: fileID, position: position, duration: duration})
	return s.real.SaveProgress(ctx, movieID, fileID, position, duration, settings, versions...)
}
func (s *playbackStub) DeleteHistory(ctx context.Context, movieID int) (int, error) {
	s.removed = append(s.removed, movieID)
	return s.real.DeleteHistory(ctx, movieID)
}

type artworkStub map[string][]byte

func (s artworkStub) ReadURL(url string) ([]byte, error) {
	if body, ok := s[url]; ok {
		return body, nil
	}
	return nil, domain.E(domain.KindNotFound, "missing", nil)
}

type actorsStub struct {
	details map[int]actors.Detail
	avatars map[int][]byte
}

func (s *actorsStub) Detail(_ context.Context, id int) (actors.Detail, error) {
	detail, ok := s.details[id]
	if !ok {
		return actors.Detail{}, actors.ErrNotFound
	}
	return detail, nil
}

func (s *actorsStub) Avatar(_ context.Context, id int) (domain.Media, bool, error) {
	body, ok := s.avatars[id]
	if !ok {
		return domain.Media{}, false, nil
	}
	return domain.Media{Body: body, ContentType: "image/jpeg"}, true, nil
}

func fixture(t *testing.T) (*Service, *libraryStub, *playbackStub, artworkStub, *ent.Client) {
	t.Helper()
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()
	release := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	created, err := store.Client.Movie.Create().
		SetCode("ABP-123").SetTitle("Fixture Movie").SetReleaseDate(release).
		SetDuration(120).SetRating(8.5).SetRating10(8.5).
		SetCover("/api/library/artwork/" + strings.Repeat("a", 64)).
		SetPoster("/api/library/artwork/" + strings.Repeat("b", 64)).
		SetFanarts([]string{"/api/library/artwork/" + strings.Repeat("c", 64)}).
		Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Client.File.Create().
		SetFileID("local-123").SetName("ABP-123.mp4").SetSize(1).
		SetAccountID("local").SetRootID("local").SetPath("ABP-123.mp4").
		SetMovieID(created.ID).Save(ctx); err != nil {
		t.Fatal(err)
	}
	actorOne, err := store.Client.ActorProfile.Create().
		SetMatchKey("actor-one").SetName("演员甲").SetAvatar("https://img.test/actor-one.jpg").
		SetSummary("演员甲简介").SetBirthday("2000-01-02").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	actorTwo, err := store.Client.ActorProfile.Create().
		SetMatchKey("actor-two").SetName("演员乙").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		sourceID string
		name     string
		profile  int
	}{{"1", "演员甲(provider)", actorOne.ID}, {"2", "演员乙(provider)", actorTwo.ID}} {
		if _, err := store.Client.Actor.Create().
			SetProvider("fanza").SetSourceID(row.sourceID).SetName(row.name).
			SetProfileID(row.profile).AddMovieIDs(created.ID).Save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	actorSvc := &actorsStub{
		details: map[int]actors.Detail{
			actorOne.ID: {Summary: actors.Summary{Key: strconv.Itoa(actorOne.ID), Name: "演员甲"}, SummaryText: "演员甲简介", Birthday: "2000-01-02"},
			actorTwo.ID: {Summary: actors.Summary{Key: strconv.Itoa(actorTwo.ID), Name: "演员乙"}},
		},
		avatars: map[int][]byte{actorOne.ID: []byte("actor-one-avatar")},
	}
	cover := created.Cover
	poster := created.Poster
	listMovie := library.Movie{
		ID: created.ID, Code: created.Code, Title: created.Title, Cover: cover, Poster: poster,
		Fanart: created.Fanarts[0], ReleaseDate: "2026-01-02", Duration: 120, Rating: 8.5,
		Maker: &library.Entity{Name: "Studio A"}, Series: &library.Entity{Name: "Series B"},
		Actors: []library.Entity{
			{Provider: "fanza", ID: "1", Name: "演员甲(provider)"},
			{Provider: "fanza", ID: "2", Name: "演员乙(provider)"},
		},
		Tags: []library.Tag{{Name: "Drama"}},
	}
	detail := library.MovieDetail{LibraryID: created.ID}
	detail.Code, detail.Title, detail.Plot, detail.ReleaseDate = "ABP-123", "Fixture Movie", "Plot", "2026-01-02"
	detail.Duration, detail.Rating = 120, 8.5
	detail.Actors = []domain.Actor{
		{Provider: "fanza", ID: "1", Name: "演员甲(provider)"},
		{Provider: "fanza", ID: "2", Name: "演员乙(provider)"},
	}
	detail.Tags = []domain.Tag{{Name: "Drama"}}
	detail.Maker = &domain.Maker{Name: "Studio A"}
	detail.Series = &domain.Series{Name: "Series B"}
	lib := &libraryStub{movies: []library.Movie{listMovie}, detail: detail}
	play := &playbackStub{
		db:   store.Client,
		real: playback.New(store.Client, nil, time.Hour, nil),
		file: playback.PrimaryFile{FileID: "local-123", Name: "ABP-123.mp4", Local: true},
	}
	artwork := artworkStub{
		"/api/library/artwork/" + strings.Repeat("b", 64): []byte("poster-bytes"),
		"/api/library/artwork/" + strings.Repeat("c", 64): []byte("fanart-bytes"),
		"/api/library/artwork/" + strings.Repeat("a", 64): []byte("cover-bytes"),
	}
	svc, err := New(ctx, store.Client, lib, play, artwork, actorSvc, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, SettingsUpdate{Enabled: true, Username: "miyabi", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	return svc, lib, play, artwork, store.Client
}

func TestAuthenticationAndTokenVerification(t *testing.T) {
	svc, _, _, _, _ := fixture(t)
	if _, err := svc.Authenticate("miyabi", "wrong", DeviceInfo{Client: "Test"}); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("wrong password error = %v", err)
	}
	if _, err := svc.Authenticate("other", "secret", DeviceInfo{}); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("wrong username error = %v", err)
	}
	result, err := svc.Authenticate("miyabi", "secret", DeviceInfo{Client: "Infuse", Device: "Apple TV", DeviceID: "device-1", Version: "1.0"})
	if err != nil {
		t.Fatal(err)
	}
	if result.AccessToken == "" || result.User.Name != "miyabi" || !result.User.HasPassword || result.ServerId == "" {
		t.Fatalf("auth result = %+v", result)
	}
	if result.SessionInfo.Client != "Infuse" || result.SessionInfo.DeviceId != "device-1" {
		t.Fatalf("session info = %+v", result.SessionInfo)
	}
	if !svc.VerifyToken(result.AccessToken) || svc.VerifyToken("invalid") {
		t.Fatal("token verification mismatch")
	}
}

func TestSettingsValidationPersistenceAndPasswordRotation(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()
	svc, err := New(ctx, store.Client, nil, nil, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if settings := svc.Settings(); settings.Enabled || settings.Username != DefaultUsername || settings.HasPassword || svc.Enabled() {
		t.Fatalf("default settings = %+v enabled=%v", settings, svc.Enabled())
	}
	if _, err := svc.UpdateSettings(ctx, SettingsUpdate{Enabled: true, Username: "miyabi"}); !domain.IsKind(err, domain.KindInvalid) {
		t.Fatalf("missing password error = %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, SettingsUpdate{Enabled: true, Username: " "}); !domain.IsKind(err, domain.KindInvalid) {
		t.Fatalf("missing username error = %v", err)
	}
	settings, err := svc.UpdateSettings(ctx, SettingsUpdate{Enabled: true, Username: "admin", Password: "first-pass"})
	if err != nil || !settings.Enabled || settings.Username != "admin" || !settings.HasPassword {
		t.Fatalf("enabled settings = %+v err=%v", settings, err)
	}
	auth, err := svc.Authenticate("admin", "first-pass", DeviceInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, SettingsUpdate{Enabled: true, Username: "admin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate("admin", "first-pass", DeviceInfo{}); err != nil {
		t.Fatalf("blank password did not preserve saved password: %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, SettingsUpdate{Enabled: true, Username: "admin", Password: "second-pass"}); err != nil {
		t.Fatal(err)
	}
	if svc.VerifyToken(auth.AccessToken) {
		t.Fatal("token survived password rotation")
	}
	if _, err := svc.Authenticate("admin", "first-pass", DeviceInfo{}); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("old password error = %v", err)
	}
	secondAuth, err := svc.Authenticate("admin", "second-pass", DeviceInfo{})
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := svc.UpdateSettings(ctx, SettingsUpdate{Enabled: false})
	if err != nil || disabled.Username != "admin" || svc.Enabled() || svc.VerifyToken(secondAuth.AccessToken) {
		t.Fatalf("disable settings = %+v err=%v", disabled, err)
	}
	if _, err := svc.UpdateSettings(ctx, SettingsUpdate{Enabled: true, Username: "admin"}); err != nil {
		t.Fatal(err)
	}
	if svc.VerifyToken(secondAuth.AccessToken) {
		t.Fatal("token revived after disabling and re-enabling")
	}
	if _, err := svc.Authenticate("admin", "second-pass", DeviceInfo{}); err != nil {
		t.Fatalf("re-enabled password login failed: %v", err)
	}
	reloaded, err := New(ctx, store.Client, nil, nil, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if settings := reloaded.Settings(); !settings.Enabled || settings.Username != "admin" || !settings.HasPassword {
		t.Fatalf("reloaded settings = %+v", settings)
	}
	if _, err := reloaded.Authenticate("admin", "second-pass", DeviceInfo{}); err != nil {
		t.Fatalf("reloaded password login failed: %v", err)
	}
}

func TestItemsAndItemDetailExposeMetadataImagesAndContinueWatching(t *testing.T) {
	svc, _, play, _, db := fixture(t)
	ctx := t.Context()
	if err := play.SaveProgress(ctx, 1, "local-123", 30, 120, nil); err != nil {
		t.Fatal(err)
	}
	page, err := svc.Items(ctx, ItemsQuery{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if page.TotalRecordCount != 1 || len(page.Items) != 1 {
		t.Fatalf("items page = %+v", page)
	}
	item := page.Items[0]
	if item.Id != "1" || item.Name != "Fixture Movie" || item.Type != "Movie" || item.MediaType != "Video" {
		t.Fatalf("item = %+v", item)
	}
	if item.RunTimeTicks != 120*60*ticksPerSecond || item.CommunityRating != 8.5 || item.ProductionYear != 2026 {
		t.Fatalf("item numbers = %+v", item)
	}
	if item.ImageTags["Primary"] == "" || item.ImageTags["Backdrop"] == "" || len(item.BackdropImageTags) != 1 {
		t.Fatalf("item image tags = %+v", item.ImageTags)
	}
	if len(item.People) != 2 || item.People[0].Type != "Actor" || item.SeriesName != "Series B" {
		t.Fatalf("item people = %+v series=%q", item.People, item.SeriesName)
	}
	if !strings.HasPrefix(item.People[0].Id, actorIDPrefix) || item.People[0].Name != "演员甲" ||
		item.People[0].PrimaryImageTag == "" {
		t.Fatalf("movie people actor mapping = %+v", item.People)
	}
	if item.People[1].Id == "" || item.People[1].Name != "演员乙" || item.People[1].PrimaryImageTag != "" {
		t.Fatalf("second movie actor mapping = %+v", item.People[1])
	}
	if item.UserData.PlaybackPositionTicks != 30*ticksPerSecond || item.UserData.Played {
		t.Fatalf("user data = %+v", item.UserData)
	}

	detail, err := svc.Item(ctx, "1")
	if err != nil || detail.Overview != "Plot" || detail.UserData.PlaybackPositionTicks != 30*ticksPerSecond {
		t.Fatalf("detail = %+v err=%v", detail, err)
	}
	resume, err := svc.Resume(ctx, 0, 20)
	if err != nil || resume.TotalRecordCount != 1 || len(resume.Items) != 1 || resume.Items[0].Id != "1" {
		t.Fatalf("resume = %+v err=%v", resume, err)
	}

	body, err := svc.Image(ctx, "1", "Primary")
	if err != nil || string(body) != "poster-bytes" {
		t.Fatalf("primary image = %q err=%v", body, err)
	}
	body, err = svc.Image(ctx, "1", "Backdrop")
	if err != nil || string(body) != "fanart-bytes" {
		t.Fatalf("backdrop image = %q err=%v", body, err)
	}

	if item.People[1].PrimaryImageTag != "" {
		t.Fatalf("actor without avatar should not expose a tag: %+v", item.People[1])
	}
	person, err := svc.Item(ctx, item.People[0].Id)
	if err != nil || person.Type != "Person" || person.Name != "演员甲" ||
		person.Overview != "演员甲简介" || person.ProductionYear != 2000 ||
		person.ImageTags["Primary"] == "" ||
		person.ImageTags["Primary"] != item.People[0].PrimaryImageTag {
		t.Fatalf("person item = %+v err=%v", person, err)
	}
	avatar, err := svc.Image(ctx, item.People[0].Id, "Primary")
	if err != nil || string(avatar) != "actor-one-avatar" {
		t.Fatalf("person avatar = %q err=%v", avatar, err)
	}
	avatar, err = svc.PersonImage(ctx, item.People[0].Id, "Primary")
	if err != nil || string(avatar) != "actor-one-avatar" {
		t.Fatalf("strict person avatar = %q err=%v", avatar, err)
	}
	if _, err := svc.Image(ctx, item.People[1].Id, "Primary"); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("missing person avatar error = %v", err)
	}
	if _, err := svc.Person(ctx, item.People[1].Id); err != nil {
		t.Fatalf("person without avatar = %v", err)
	}
	if person, err := svc.Person(ctx, item.People[1].Id); err != nil || person.ImageTags["Primary"] != "" {
		t.Fatalf("person without avatar image tag = %+v err=%v", person, err)
	}
	if _, err := svc.Person(ctx, "1"); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("movie id accepted as person: %v", err)
	}
	if _, err := svc.PersonImage(ctx, "1", "Primary"); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("movie id accepted as person image: %v", err)
	}
	_ = db
}

func TestItemsFiltersByActorPersonIDs(t *testing.T) {
	svc, lib, _, _, _ := fixture(t)
	page, err := svc.Items(t.Context(), ItemsQuery{PersonIDs: []string{"miyabi-actor-1, miyabi-actor-2"}})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("person items = %+v err=%v", page, err)
	}
	if got := lib.lastFilter.ActorProfileIDs; len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("actor profile filter = %v", got)
	}
	empty, err := svc.Items(t.Context(), ItemsQuery{PersonIDs: []string{"not-an-actor"}})
	if err != nil || len(empty.Items) != 0 || empty.TotalRecordCount != 0 {
		t.Fatalf("invalid person filter = %+v err=%v", empty, err)
	}
	page, err = svc.Items(t.Context(), ItemsQuery{PersonIDs: []string{""}})
	if err != nil || len(page.Items) != 1 || lib.lastFilter.ActorProfileIDs != nil {
		t.Fatalf("blank person filter = %+v filter=%v err=%v", page, lib.lastFilter.ActorProfileIDs, err)
	}
}

func TestMergedActorRedirectsCanonicalPersonAndFilterIDs(t *testing.T) {
	svc, lib, _, _, _ := fixture(t)
	ctx := t.Context()
	stub := svc.actors.(*actorsStub)
	var oldID, canonicalID int
	for id, detail := range stub.details {
		if detail.Name == "演员乙" {
			oldID = id
		}
		if detail.Name == "演员甲" {
			canonicalID = id
		}
	}
	stub.details[oldID] = actors.Detail{
		Summary:  actors.Summary{Key: strconv.Itoa(canonicalID), Name: "演员甲"},
		Birthday: "2000-01-02",
	}
	person, err := svc.Person(ctx, "miyabi-actor-"+strconv.Itoa(oldID))
	if err != nil || person.Id != "miyabi-actor-"+strconv.Itoa(canonicalID) || person.Name != "演员甲" {
		t.Fatalf("redirected person = %+v err=%v", person, err)
	}
	avatar, err := svc.PersonImage(ctx, "miyabi-actor-"+strconv.Itoa(oldID), "Primary")
	if err != nil || string(avatar) != "actor-one-avatar" {
		t.Fatalf("redirected avatar = %q err=%v", avatar, err)
	}
	if _, err := svc.Items(ctx, ItemsQuery{PersonIDs: []string{"miyabi-actor-" + strconv.Itoa(oldID)}}); err != nil {
		t.Fatal(err)
	}
	if got := lib.lastFilter.ActorProfileIDs; len(got) != 1 || got[0] != canonicalID {
		t.Fatalf("redirected filter ids = %v", got)
	}
}

func TestItemsPaginationHandlesOffsetsAndPastEnd(t *testing.T) {
	svc, lib, _, _, _ := fixture(t)
	lib.movies = make([]library.Movie, 120)
	for index := range lib.movies {
		lib.movies[index] = library.Movie{
			ID: index + 1, Code: fmt.Sprintf("ABP-%03d", index+1), Title: "Movie",
		}
	}
	ctx := t.Context()
	page, err := svc.Items(ctx, ItemsQuery{StartIndex: 95, Limit: 10})
	if err != nil || page.TotalRecordCount != 120 || len(page.Items) != 10 ||
		page.Items[0].Id != "96" || page.Items[9].Id != "105" {
		t.Fatalf("unaligned page = %+v err=%v", page, err)
	}
	page, err = svc.Items(ctx, ItemsQuery{StartIndex: 130, Limit: 10})
	if err != nil || page.TotalRecordCount != 120 || len(page.Items) != 0 {
		t.Fatalf("past-end page = %+v err=%v", page, err)
	}
	page, err = svc.Items(ctx, ItemsQuery{StartIndex: 50, Limit: 100})
	if err != nil || page.TotalRecordCount != 120 || len(page.Items) != 70 ||
		page.Items[0].Id != "51" || page.Items[69].Id != "120" {
		t.Fatalf("large window page = %+v err=%v", page, err)
	}
}

func TestStreamFileValidatesMovieAndScope(t *testing.T) {
	svc, _, _, _, _ := fixture(t)
	ctx := t.Context()
	ref, local, err := svc.StreamFile(ctx, 1, "local-123")
	if err != nil || ref != "local-123" || !local {
		t.Fatalf("stream file = %q local=%v err=%v", ref, local, err)
	}
	if _, _, err := svc.StreamFile(ctx, 1, "other-file"); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("foreign media source error = %v", err)
	}
	if _, _, err := svc.StreamFile(ctx, 999, "local-123"); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("missing movie error = %v", err)
	}
}

func TestPlaybackInfoReturnsUntranscodedDirectStream(t *testing.T) {
	svc, _, _, _, _ := fixture(t)
	info, err := svc.PlaybackInfo(t.Context(), 1, "http://miyabi.example:8080/", "emby-token")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.MediaSources) != 1 {
		t.Fatalf("media sources = %+v", info.MediaSources)
	}
	source := info.MediaSources[0]
	if !source.SupportsDirectPlay || !source.SupportsDirectStream || source.SupportsTranscoding {
		t.Fatalf("direct play flags = %+v", source)
	}
	if !strings.HasPrefix(source.DirectStreamUrl, "http://miyabi.example:8080/emby/Videos/1/stream.mp4?") {
		t.Fatalf("direct stream url = %q", source.DirectStreamUrl)
	}
	if !strings.Contains(source.DirectStreamUrl, "MediaSourceId=local-123") ||
		!strings.Contains(source.DirectStreamUrl, "api_key=emby-token") {
		t.Fatalf("direct stream url missing file/token = %q", source.DirectStreamUrl)
	}
	if source.Container != "mp4" || source.Path != source.DirectStreamUrl || len(source.MediaStreams) != 1 ||
		source.MediaStreams[0].Type != "Video" || source.MediaStreams[0].Codec != "h264" {
		t.Fatalf("media source = %+v streams=%+v", source, source.MediaStreams)
	}
}

func TestProgressAndPlayedStateSynchronizeWatchHistory(t *testing.T) {
	svc, _, play, _, _ := fixture(t)
	ctx := t.Context()
	generation, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	if err := play.real.SaveProgress(ctx, 1, "local-123", 10, 120, nil,
		domain.PlaybackProgressVersion{Generation: generation.String(), Sequence: 5}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveProgress(ctx, 1, 60*ticksPerSecond, "local-123"); err != nil {
		t.Fatal(err)
	}
	item, err := svc.Item(ctx, "1")
	if err != nil || item.UserData.PlaybackPositionTicks != 60*ticksPerSecond || item.UserData.Played {
		t.Fatalf("progress item = %+v err=%v", item.UserData, err)
	}
	data, err := svc.MarkPlayed(ctx, 1, true)
	if err != nil || !data.Played || data.PlayCount != 1 || data.PlayedPercentage != 100 {
		t.Fatalf("played data = %+v err=%v", data, err)
	}
	resume, err := svc.Resume(ctx, 0, 20)
	if err != nil || resume.TotalRecordCount != 0 {
		t.Fatalf("resume after played = %+v err=%v", resume, err)
	}
	data, err = svc.MarkPlayed(ctx, 1, false)
	if err != nil || data.Played || len(play.removed) != 1 {
		t.Fatalf("unplayed data = %+v removed=%v err=%v", data, play.removed, err)
	}
}
