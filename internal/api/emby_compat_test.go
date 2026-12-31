package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/embycompat"
	"github.com/ppxb/miyabi/internal/strm"
)

type embyCompatStub struct {
	auth         embycompat.AuthResult
	authErr      error
	items        embycompat.ItemQueryResult
	item         embycompat.Item
	playbackInfo embycompat.PlaybackInfo
	image        []byte
	lastProgress struct {
		movieID int
		ticks   int64
		fileRef string
	}
	lastPlayed  []int
	lastBase    string
	lastToken   string
	streamFile  string
	streamLocal bool
	streamErr   error
	disabled    bool
	settings    embycompat.Settings
}

func (s *embyCompatStub) Enabled() bool { return !s.disabled }
func (s *embyCompatStub) Settings() embycompat.Settings {
	if !s.settings.Enabled && !s.settings.HasPassword && s.settings.Username == "" {
		return embycompat.Settings{Enabled: true, Username: "miyabi", HasPassword: true}
	}
	return s.settings
}
func (s *embyCompatStub) UpdateSettings(_ context.Context, update embycompat.SettingsUpdate) (embycompat.Settings, error) {
	username := update.Username
	if username == "" {
		if update.Enabled {
			return embycompat.Settings{}, domain.E(domain.KindInvalid, "请填写用户名", nil)
		}
		username = s.Settings().Username
	}
	settings := embycompat.Settings{Enabled: update.Enabled, Username: username, HasPassword: s.settings.HasPassword || update.Password != ""}
	s.settings = settings
	return settings, nil
}
func (s *embyCompatStub) Authenticate(username, password string, _ embycompat.DeviceInfo) (embycompat.AuthResult, error) {
	if s.authErr != nil {
		return embycompat.AuthResult{}, s.authErr
	}
	return s.auth, nil
}
func (s *embyCompatStub) VerifyToken(token string) bool { return token == "valid-token" }
func (s *embyCompatStub) PublicUser() embycompat.User {
	return embycompat.User{Id: "miyabi-user", Name: "miyabi"}
}
func (s *embyCompatStub) PublicSystemInfo() embycompat.PublicSystemInfo {
	return embycompat.PublicSystemInfo{ServerName: "Miyabi", ProductName: "Emby Server", Id: "server-id", Version: "4.8.0.0"}
}
func (s *embyCompatStub) SystemInfo() embycompat.SystemInfo {
	return embycompat.SystemInfo{PublicSystemInfo: s.PublicSystemInfo()}
}
func (s *embyCompatStub) Views() embycompat.ItemQueryResult { return s.items }
func (s *embyCompatStub) Items(context.Context, embycompat.ItemsQuery) (embycompat.ItemQueryResult, error) {
	return s.items, nil
}
func (s *embyCompatStub) Item(_ context.Context, id string) (embycompat.Item, error) {
	if id != "1" && !strings.HasPrefix(id, "miyabi-actor-") {
		return embycompat.Item{}, domain.E(domain.KindNotFound, "影片不存在", nil)
	}
	return s.item, nil
}
func (s *embyCompatStub) Person(_ context.Context, id string) (embycompat.Item, error) {
	if !strings.HasPrefix(id, "miyabi-actor-") {
		return embycompat.Item{}, domain.E(domain.KindNotFound, "演员不存在", nil)
	}
	return embycompat.Item{Id: id, Name: "Actor", Type: "Person"}, nil
}
func (s *embyCompatStub) Latest(context.Context, int) ([]embycompat.Item, error) {
	return s.items.Items, nil
}
func (s *embyCompatStub) Resume(context.Context, int, int) (embycompat.ItemQueryResult, error) {
	return s.items, nil
}
func (s *embyCompatStub) Image(context.Context, string, string) ([]byte, error) { return s.image, nil }
func (s *embyCompatStub) PersonImage(_ context.Context, id, _ string) ([]byte, error) {
	if !strings.HasPrefix(id, "miyabi-actor-") {
		return nil, domain.E(domain.KindNotFound, "演员头像不存在", nil)
	}
	return s.image, nil
}
func (s *embyCompatStub) PlaybackInfo(_ context.Context, _ int, base, token string) (embycompat.PlaybackInfo, error) {
	s.lastBase, s.lastToken = base, token
	return s.playbackInfo, nil
}
func (s *embyCompatStub) StreamFile(_ context.Context, movieID int, mediaSourceID string) (string, bool, error) {
	if s.streamErr != nil {
		return "", false, s.streamErr
	}
	if s.streamFile == "" {
		return "", false, domain.E(domain.KindNotFound, "没有可播放的视频文件", nil)
	}
	return s.streamFile, s.streamLocal, nil
}
func (s *embyCompatStub) SaveProgress(_ context.Context, movieID int, ticks int64, fileRef string) error {
	s.lastProgress.movieID, s.lastProgress.ticks, s.lastProgress.fileRef = movieID, ticks, fileRef
	return nil
}
func (s *embyCompatStub) MarkPlayed(_ context.Context, movieID int, played bool) (embycompat.UserItemData, error) {
	s.lastPlayed = append(s.lastPlayed, movieID)
	return embycompat.UserItemData{Played: played}, nil
}

type embyLocalPlayStub struct {
	PlayManager
	path string
}

func (s *embyLocalPlayStub) LocalStream(context.Context, string) (string, string, error) {
	return s.path, "", nil
}

type embySTRMStub struct {
	STRMRelay
	url string
}

func (s *embySTRMStub) Resolve(context.Context, string, string) (strm.Stream, error) {
	return embyStreamStub{s.url}, nil
}

type embyStreamStub struct{ address string }

func (s embyStreamStub) URL() string { return s.address }
func (s embyStreamStub) Probe(context.Context, http.Header) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
}

func embyTestRouter(t *testing.T, manager *embyCompatStub) *gin.Engine {
	t.Helper()
	return NewRouter(Dependencies{
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Access:     NewAccessGateService("", ""),
		EmbyCompat: manager,
		Play:       &embyLocalPlayStub{},
		STRM:       &embySTRMStub{},
	})
}

func embyRequest(router http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	reader := strings.NewReader(body)
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("X-Emby-Token", token)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestEmbyCompatRoutesRequireTokenAndServeItems(t *testing.T) {
	manager := &embyCompatStub{
		items: embycompat.ItemQueryResult{
			Items:            []embycompat.Item{{Id: "1", Name: "Fixture", Type: "Movie"}},
			TotalRecordCount: 1,
		},
		item: embycompat.Item{Id: "1", Name: "Fixture", Type: "Movie"},
	}
	router := embyTestRouter(t, manager)

	for _, path := range []string{"/emby/System/Info/Public", "/System/Info/Public"} {
		w := embyRequest(router, http.MethodGet, path, "", "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Emby Server") {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := embyRequest(router, http.MethodGet, "/emby/Users/u/Views", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing token = %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{
		"/emby/Users/u/Views?api_key=valid-token",
		"/Users/u/Views?api_key=valid-token",
		"/emby/Users/u/Items?api_key=valid-token",
		"/Items?api_key=valid-token",
		"/emby/Users/u/Items/Resume?api_key=valid-token",
		"/Items/Resume?api_key=valid-token",
		"/Items/Latest?api_key=valid-token",
		"/Items/1?api_key=valid-token",
		"/Users/u/Items/1?api_key=valid-token",
		"/emby/Persons/miyabi-actor-1?api_key=valid-token",
		"/Items/miyabi-actor-1?api_key=valid-token",
	} {
		w := embyRequest(router, http.MethodGet, path, "", "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body.String())
		}
	}
	w := embyRequest(router, http.MethodGet, "/emby/Unsupported/Path", "valid-token", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown emby path = %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/emby/Persons/1?api_key=valid-token", "/emby/Persons/miyabi-movies?api_key=valid-token"} {
		w = embyRequest(router, http.MethodGet, path, "", "")
		if w.Code != http.StatusNotFound {
			t.Fatalf("non-person route %s = %d %s", path, w.Code, w.Body.String())
		}
	}
	if w = embyRequest(router, http.MethodGet, "/emby/Persons/1/Images/Primary?api_key=valid-token", "", ""); w.Code != http.StatusNotFound {
		t.Fatalf("non-person image = %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/emby/Users/u/Items/Resume?api_key=valid-token", "/Items/Resume?api_key=valid-token"} {
		w = embyRequest(router, http.MethodGet, path, "", "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"TotalRecordCount":1`) {
			t.Fatalf("resume route %s = %d %s", path, w.Code, w.Body.String())
		}
	}
	if !isEmbyCompatPath("/emby/System/Info/Public") || !isEmbyCompatPath("/Items") || isEmbyCompatPath("/movies") {
		t.Fatal("emby compat path classification mismatch")
	}
}

func TestBuiltinEmbySettingsAndDisabledState(t *testing.T) {
	manager := &embyCompatStub{settings: embycompat.Settings{Enabled: true, Username: "miyabi", HasPassword: true}}
	router := embyTestRouter(t, manager)
	w := embyRequest(router, http.MethodGet, "/api/settings/builtin-emby", "", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"username":"miyabi"`) {
		t.Fatalf("settings get = %d %s", w.Code, w.Body.String())
	}
	w = embyRequest(router, http.MethodPut, "/api/settings/builtin-emby", "",
		`{"enabled":true,"username":"admin","password":"secret"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"username":"admin"`) {
		t.Fatalf("settings put = %d %s", w.Code, w.Body.String())
	}
	w = embyRequest(router, http.MethodPut, "/api/settings/builtin-emby", "", `{"enabled":true,"username":""}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid settings put = %d %s", w.Code, w.Body.String())
	}
	w = embyRequest(router, http.MethodPut, "/api/settings/builtin-emby", "", `{"enabled":false}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"username":"admin"`) ||
		strings.Contains(w.Body.String(), `"password":`) || strings.Contains(w.Body.String(), `"password_hash"`) {
		t.Fatalf("disable settings put = %d %s", w.Code, w.Body.String())
	}

	manager.disabled = true
	w = embyRequest(router, http.MethodGet, "/emby/System/Info/Public", "", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled emby route = %d %s", w.Code, w.Body.String())
	}
}

func TestEmbyCompatLoginPlaybackProgressAndPlayed(t *testing.T) {
	manager := &embyCompatStub{
		auth: embycompat.AuthResult{AccessToken: "valid-token", ServerId: "server-id"},
		playbackInfo: embycompat.PlaybackInfo{MediaSources: []embycompat.MediaSource{
			{Id: "file", DirectStreamUrl: "http://miyabi/emby/Videos/1/stream.mp4"},
		}},
	}
	router := embyTestRouter(t, manager)

	w := embyRequest(router, http.MethodPost, "/emby/Users/AuthenticateByName", "",
		`{"Username":"miyabi","Password":"secret"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "valid-token") {
		t.Fatalf("login = %d %s", w.Code, w.Body.String())
	}

	w = embyRequest(router, http.MethodPost, "/Items/1/PlaybackInfo", "valid-token", "")
	if w.Code != http.StatusOK || manager.lastToken != "valid-token" || manager.lastBase == "" {
		t.Fatalf("playback info = %d %s base=%q token=%q", w.Code, w.Body.String(), manager.lastBase, manager.lastToken)
	}

	w = embyRequest(router, http.MethodPost, "/Users/u/PlayingItems/1/Progress?PositionTicks=600000000&MediaSourceId=file", "valid-token", "")
	if w.Code != http.StatusNoContent || manager.lastProgress.movieID != 1 ||
		manager.lastProgress.ticks != 600_000_000 || manager.lastProgress.fileRef != "file" {
		t.Fatalf("progress = %d %s %+v", w.Code, w.Body.String(), manager.lastProgress)
	}

	w = embyRequest(router, http.MethodPost, "/Sessions/Playing/Stopped", "valid-token",
		`{"ItemId":"2","PositionTicks":300000000,"MediaSourceId":"other-file"}`)
	if w.Code != http.StatusNoContent || manager.lastProgress.movieID != 2 ||
		manager.lastProgress.ticks != 300_000_000 || manager.lastProgress.fileRef != "other-file" {
		t.Fatalf("session stopped = %d %s %+v", w.Code, w.Body.String(), manager.lastProgress)
	}

	w = embyRequest(router, http.MethodPost, "/Users/u/PlayedItems/1", "valid-token", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"Played":true`) {
		t.Fatalf("played = %d %s", w.Code, w.Body.String())
	}
}

func TestEmbyCompatImageAndStreamRoutes(t *testing.T) {
	manager := &embyCompatStub{image: []byte("image-bytes")}
	router := embyTestRouter(t, manager)

	w := embyRequest(router, http.MethodGet, "/Items/1/Images/Primary?api_key=valid-token", "", "")
	if w.Code != http.StatusOK || w.Body.String() != "image-bytes" {
		t.Fatalf("image = %d %q", w.Code, w.Body.String())
	}
	w = embyRequest(router, http.MethodGet, "/emby/Persons/miyabi-actor-1/Images/Primary?api_key=valid-token", "", "")
	if w.Code != http.StatusOK || w.Body.String() != "image-bytes" {
		t.Fatalf("person image = %d %q", w.Code, w.Body.String())
	}

	path := t.TempDir() + "/local.mp4"
	if err := os.WriteFile(path, []byte("video-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewRouter(Dependencies{
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Access:     NewAccessGateService("", ""),
		EmbyCompat: manager,
		Play:       &embyLocalPlayStub{path: path},
		STRM:       &embySTRMStub{url: "https://cdn.example/direct.mp4"},
	})
	manager.streamFile, manager.streamLocal = "local-1", true
	w = embyRequest(r, http.MethodGet, "/emby/Videos/1/stream.mp4?MediaSourceId=local-1&api_key=valid-token", "", "")
	if w.Code != http.StatusOK || w.Body.String() != "video-bytes" {
		t.Fatalf("local stream = %d %q", w.Code, w.Body.String())
	}
	manager.streamFile, manager.streamLocal = "~1.YWNj.123", false
	w = embyRequest(r, http.MethodGet, "/emby/Videos/1/stream.mp4?MediaSourceId=~1.YWNj.123&api_key=valid-token", "", "")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://cdn.example/direct.mp4" {
		t.Fatalf("cloud stream = %d location=%q", w.Code, w.Header().Get("Location"))
	}
	manager.streamErr = domain.E(domain.KindNotFound, "播放文件不属于当前影片", nil)
	w = embyRequest(r, http.MethodGet, "/emby/Videos/999/stream.mp4?MediaSourceId=~1.YWNj.123&api_key=valid-token", "", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("foreign stream = %d %s", w.Code, w.Body.String())
	}
}
