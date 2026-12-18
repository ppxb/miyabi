package api

import (
	"context"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/mediapath"
)

// requestBase reconstructs the externally reachable base URL of this Miyabi
// instance. The browser's own origin wins when it is not loopback; a loopback
// request (for example the web UI opened on the server itself) falls back to
// the configured public address so links handed to a phone never point at
// 127.0.0.1.
func requestBase(c *gin.Context, requestedOrigin, publicURL string) string {
	if base, ok := normalizeBaseURL(requestedOrigin); ok && !isLoopbackBase(base) {
		return base
	}
	if isLoopbackHost(c.Request.Host) {
		if base, ok := normalizeBaseURL(publicURL); ok {
			return base
		}
	}
	scheme := "http"
	if isHTTPS(c) {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host
}

// normalizeBaseURL accepts an absolute http(s) base without credentials, query
// or fragment, trimming trailing slashes so callers can append API paths.
func normalizeBaseURL(raw string) (string, bool) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	return raw, true
}

func isLoopbackBase(base string) bool {
	u, err := url.Parse(base)
	return err == nil && isLoopbackHost(u.Host)
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if parsed, _, err := net.SplitHostPort(hostport); err == nil {
		host = parsed
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// mpvTargets returns the video URL and the stable relay URL an external player
// should use. URL shapes stay in the API layer; strm only resolves media.
func mpvTargets(ctx context.Context, relay STRMRelay, fileID, provider string, local bool, base, token, userAgent string) (videoURL, relayURL string) {
	if local {
		return mediapath.WithToken(base+mediapath.LocalPlay+fileID, token), ""
	}
	relayURL = mediapath.WithToken(base+mediapath.STRMPlay+fileID, token)
	if provider == drive.ProviderGuangya || provider == drive.ProviderPikPak {
		stream, err := relay.Resolve(ctx, fileID, userAgent)
		if err == nil && stream.URL() != "" {
			return stream.URL(), relayURL
		}
		if err != nil {
			slog.WarnContext(ctx, "resolve direct playback url failed",
				"file_id", fileID, "provider", provider, "error", err)
		}
	}
	return relayURL, relayURL
}

// mpvLinkHandler builds a miyabi-mpv:// deep link for a movie: the video stream
// URL and the subtitle file URL, both usable by an external player without a
// session cookie. When access is password-protected, the fixed STRM token
// authorizes them, mirroring how exported .strm files work.
const mpvUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

func mpvLinkHandler(play PlayManager, relay STRMRelay, subtitles SubtitleManager, server ServerSettings, token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[struct {
			MovieID int    `form:"movie_id" binding:"required,min=1"`
			Origin  string `form:"origin" binding:"omitempty,max=512"`
		}](c)
		if !ok {
			return
		}
		file, err := play.PrimaryFile(c.Request.Context(), query.MovieID)
		if err != nil {
			respond(c, nil, err)
			return
		}
		if file.FileID == "" {
			respond(c, nil, domain.E(domain.KindNotFound, "当前挂载目录中未找到可播放文件", nil))
			return
		}
		publicURL := ""
		if server != nil {
			publicURL = server.PublicURL()
		}
		base := requestBase(c, query.Origin, publicURL)
		videoURL, relayURL := mpvTargets(c.Request.Context(), relay, file.FileID, file.Provider, file.Local, base, token, mpvUserAgent)
		link := "miyabi-mpv://play?u=" + url.QueryEscape(videoURL)
		result := gin.H{"url": link, "video_url": videoURL, "relay_url": relayURL}

		tracks, err := subtitles.List(c.Request.Context(), query.MovieID)
		if err != nil {
			respond(c, nil, err)
			return
		}
		if len(tracks) > 0 {
			subURL := mediapath.WithToken(base+mediapath.SubtitleFile+strconv.Itoa(tracks[0].ID), token)
			link += "&s=" + url.QueryEscape(subURL)
			result["url"] = link
			result["subtitle_url"] = subURL
		}
		respond(c, result, nil)
	}
}

// subtitleFileHandler serves a saved subtitle decoded to UTF-8 for external
// players. It skips the cookie auth because players cannot sign in; it uses the
// same token/session policy as the STRM relay instead.
func subtitleFileHandler(subtitles SubtitleManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			TrackID int `uri:"trackID" binding:"min=1"`
		}](c)
		if !ok {
			return
		}
		text, err := subtitles.Text(c.Request.Context(), uri.TrackID)
		if err != nil {
			c.Error(err)
			return
		}
		c.Header("Content-Type", "text/plain; charset=utf-8")
		c.Header("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": text.Name}))
		c.String(http.StatusOK, text.Text)
	}
}
