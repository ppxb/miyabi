package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/playback"
)

type PlayManager interface {
	StartMovie(context.Context, int, string) (playback.Playback, error)
	StartHLS(context.Context, string, string) (playback.Playback, error)
	Stream(context.Context, string, int, string, http.Header) (*http.Response, error)
	Release(string)
	LocalStream(context.Context, string) (path, target string, err error)
	PrimaryFile(context.Context, int) (playback.PrimaryFile, error)
	SaveProgress(context.Context, int, string, float64, float64, *domain.PlaybackSettings, ...domain.PlaybackProgressVersion) error
	History(context.Context, int) (domain.WatchHistoryPage, error)
	DeleteHistory(context.Context, int) (int, error)
	ClearHistory(context.Context) (int, error)
}

func playQualitiesHandler(play PlayManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[struct {
			FileID string `form:"file_id" binding:"required,max=512"`
		}](c)
		if !ok {
			return
		}
		result, err := play.StartHLS(c.Request.Context(), query.FileID, c.Request.UserAgent())
		respond(c, result, err)
	}
}

func playProgressHandler(play PlayManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		request, ok := bindJSON[struct {
			MovieID  int                             `json:"movie_id" binding:"min=1"`
			FileID   string                          `json:"file_id" binding:"required,max=512"`
			Position float64                         `json:"position" binding:"gte=0"`
			Duration float64                         `json:"duration" binding:"gt=0"`
			Settings *domain.PlaybackSettings        `json:"settings"`
			Version  *domain.PlaybackProgressVersion `json:"version"`
		}](c)
		if !ok {
			return
		}
		var versions []domain.PlaybackProgressVersion
		if request.Version != nil {
			versions = append(versions, *request.Version)
		}
		respond(c, nil, play.SaveProgress(c.Request.Context(), request.MovieID, request.FileID, request.Position, request.Duration, request.Settings, versions...))
	}
}

func historyHandler(play PlayManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[struct {
			Page int `form:"page,default=1" binding:"min=1"`
		}](c)
		if !ok {
			return
		}
		page, err := play.History(c.Request.Context(), query.Page)
		respond(c, page, err)
	}
}

func historyDeleteHandler(play PlayManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			MovieID int `uri:"movieID" binding:"required,min=1"`
		}](c)
		if !ok {
			return
		}
		count, err := play.DeleteHistory(c.Request.Context(), uri.MovieID)
		respond(c, gin.H{"removed": count}, err)
	}
}

func historyClearHandler(play PlayManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		count, err := play.ClearHistory(c.Request.Context())
		respond(c, gin.H{"removed": count}, err)
	}
}

func playStartMovieHandler(play PlayManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[struct {
			MovieID int `form:"movie_id" binding:"required,min=1"`
		}](c)
		if !ok {
			return
		}
		result, err := play.StartMovie(c.Request.Context(), query.MovieID, c.Request.UserAgent())
		respond(c, result, err)
	}
}

// streamCacheControl keeps rewritten playlists and non-media responses
// uncacheable while allowing repeat HLS segment requests to use the browser cache.
func streamCacheControl(response *http.Response) string {
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusPartialContent {
		if !strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "mpegurl") {
			return "private, max-age=60"
		}
	}
	return "no-store"
}

func playStreamHandler(play PlayManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			ID       string `uri:"id" binding:"required,uuid"`
			Resource int    `uri:"resource" binding:"min=0"`
		}](c)
		if !ok {
			return
		}
		response, err := play.Stream(c.Request.Context(), uri.ID, uri.Resource, c.Request.Method, c.Request.Header)
		if err != nil {
			c.Error(err)
			return
		}
		defer response.Body.Close()
		for _, name := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified", "Location"} {
			if value := response.Header.Get(name); value != "" {
				c.Header(name, value)
			}
		}
		c.Header("Cache-Control", streamCacheControl(response))
		c.Status(response.StatusCode)
		if c.Request.Method != http.MethodHead {
			if _, err := io.Copy(c.Writer, response.Body); err != nil {
				c.Error(err)
			}
		}
	}
}

func playReleaseHandler(play PlayManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			ID string `uri:"id" binding:"required,uuid"`
		}](c)
		if !ok {
			return
		}
		play.Release(uri.ID)
		respond(c, nil, nil)
	}
}

// localStreamHandler serves an indexed local video from disk with Range support,
// or redirects a local .strm to the URL it wraps. It accepts the STRM token so an
// external player (MPV) without a session cookie can use it, and a signed-in
// cookie for the built-in player. Only paths inside a configured local source
// directory (validated by LocateLocalFile) are served.
func localStreamHandler(play PlayManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			FileID string `uri:"fileID" binding:"required,max=128"`
		}](c)
		if !ok {
			return
		}
		serveLocalStream(c, play, uri.FileID)
	}
}

func serveLocalStream(c *gin.Context, play PlayManager, fileID string) {
	path, target, err := play.LocalStream(c.Request.Context(), fileID)
	if err != nil {
		c.Error(err)
		return
	}
	if target != "" {
		c.Redirect(http.StatusFound, target)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = domain.E(domain.KindNotFound, "本地视频文件不存在，请重新扫描", err)
		}
		c.Error(err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		c.Error(err)
		return
	}
	http.ServeContent(c.Writer, c.Request, filepath.Base(path), info.ModTime(), file)
}
