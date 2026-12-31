package api

import (
	"bytes"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/emby"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/mediapath"
)

type Dependencies struct {
	Logger         *slog.Logger
	Access         AccessGate
	Catalogue      CatalogueManager
	Metadata       MetadataManager
	Drive          DriveManager
	Offline        OfflineManager
	Monitor        SubscriptionManager
	Settings       SubscriptionSettings
	Library        LibraryManager
	Play           PlayManager
	STRM           STRMRelay
	Tasks          TaskManager
	Artwork        ArtworkReader
	Images         *mediaimage.Cache
	ImageSigner    *ImageSigner
	Maintenance    MaintenanceManager
	Logs           LogReader
	Network        NetworkManager
	MediaServers   MediaServerManager
	Server         ServerSettings
	JavDB          JavDBManager
	Sources        SourceManager
	Actors         ActorManager
	Subtitles      SubtitleManager
	EmbyCompat     EmbyCompatManager
	Frontend       fs.FS
	STRMToken      string
	TrustedProxies []string
}

// NewRouter requires an Access gate, including when password protection is disabled.
func NewRouter(deps Dependencies) *gin.Engine {
	router := gin.New()
	if deps.ImageSigner == nil {
		signer, err := newEphemeralImageSigner()
		if err != nil {
			panic(err)
		}
		deps.ImageSigner = signer
	}

	if err := router.SetTrustedProxies(deps.TrustedProxies); err != nil {
		// Config validation should prevent this; fall back to trusting no proxy.
		deps.Logger.Error("apply trusted proxies", "error", err)
		deps.TrustedProxies = nil
		_ = router.SetTrustedProxies(nil)
	}

	router.Use(
		requestLoggingMiddleware(deps.Logger),
		requestDiagnosticsMiddleware(),
		recoveryMiddleware(deps.Logger),
		errorMiddleware(deps.Logger),
		securityHeadersMiddleware(),
		requestBodyLimitMiddleware(maxRequestBodySize),
		imageSigningMiddleware(deps.ImageSigner),
	)

	loginLimiter := newLoginRateLimiter(5, 5*time.Minute, 24*time.Hour)

	api := router.Group("/api", noStore(), forwardedHTTPS(deps.TrustedProxies))

	authAPI := api.Group("/auth")
	authAPI.GET("/config", accessConfigHandler(deps.Access))
	authAPI.POST("/login", accessLoginHandler(deps.Access, loginLimiter))

	// Local media for external players (no session cookie) and the built-in
	// player; uses the same token/session policy as the STRM relay.
	media := api.Group("", strmAuthMiddleware(deps.STRMToken, deps.Access))
	localHandler := localStreamHandler(deps.Play)
	// Exported .strm files keep this path; it must stay stable across releases.
	// Local file IDs are served from disk, everything else is a 115 file.
	relayHandler := strmStreamHandler(deps.STRM)
	strmHandler := func(c *gin.Context) {
		if strings.HasPrefix(c.Param("fileID"), domain.LocalFileIDPrefix) {
			localHandler(c)
			return
		}
		relayHandler(c)
	}
	media.GET(mediapath.STRMPlayRoute, strmHandler)
	media.HEAD(mediapath.STRMPlayRoute, strmHandler)
	media.GET(mediapath.STRMPlayFilenameRoute, strmHandler)
	media.HEAD(mediapath.STRMPlayFilenameRoute, strmHandler)

	// External players cannot send the session cookie; serve a subtitle as
	// UTF-8 text using the same token policy as the STRM relay.
	media.GET(mediapath.SubtitleFileRoute, subtitleFileHandler(deps.Subtitles))
	media.GET(mediapath.LocalPlayRoute, localHandler)
	media.HEAD(mediapath.LocalPlayRoute, localHandler)

	protected := api.Group("", authMiddleware(deps.Access))

	settingsAPI := protected.Group("/settings")
	settingsAPI.GET("/scraping", metadataSettingsHandler(deps.Metadata))
	settingsAPI.PUT("/scraping", metadataUpdateHandler(deps.Metadata))
	settingsAPI.GET("/magnet-sources", magnetSourceSettingsHandler(deps.Catalogue))
	settingsAPI.PUT("/magnet-sources", magnetSourceUpdateHandler(deps.Catalogue))
	settingsAPI.GET("/actor-sources", actorSourceSettingsHandler(deps.Actors))
	settingsAPI.PUT("/actor-sources", actorSourceUpdateHandler(deps.Actors))
	settingsAPI.GET("/system", dataInfoHandler(deps.Maintenance))
	settingsAPI.DELETE("/cache", dataClearCacheHandler(deps.Maintenance))
	settingsAPI.GET("/logs", dataLogsHandler(deps.Logs))
	settingsAPI.GET("/network", networkHandler(deps.Network))
	settingsAPI.PUT("/network", networkUpdateHandler(deps.Network))
	settingsAPI.GET("/server", serverSettingsGetHandler(deps.Server))
	settingsAPI.PUT("/server", serverSettingsUpdateHandler(deps.Server))
	if deps.EmbyCompat != nil {
		settingsAPI.GET("/builtin-emby", builtinEmbySettingsHandler(deps.EmbyCompat))
		settingsAPI.PUT("/builtin-emby", builtinEmbySettingsUpdateHandler(deps.EmbyCompat))
	}
	settingsAPI.GET("/emby", mediaServerConfigHandler(deps.MediaServers, emby.TypeEmby))
	settingsAPI.PUT("/emby", mediaServerUpdateHandler(deps.MediaServers, emby.TypeEmby))
	settingsAPI.POST("/emby/test", mediaServerTestHandler(deps.MediaServers, emby.TypeEmby))
	settingsAPI.GET("/jellyfin", mediaServerConfigHandler(deps.MediaServers, emby.TypeJellyfin))
	settingsAPI.PUT("/jellyfin", mediaServerUpdateHandler(deps.MediaServers, emby.TypeJellyfin))
	settingsAPI.POST("/jellyfin/test", mediaServerTestHandler(deps.MediaServers, emby.TypeJellyfin))
	settingsAPI.GET("/javdb", javdbConfigHandler(deps.JavDB))
	settingsAPI.GET("/javdb/status", javdbStatusHandler(deps.JavDB))
	settingsAPI.PUT("/javdb", javdbUpdateHandler(deps.JavDB))
	settingsAPI.POST("/javdb/captcha", javdbCaptchaHandler(deps.JavDB))
	settingsAPI.POST("/javdb/login", javdbLoginHandler(deps.JavDB))
	settingsAPI.GET("/subscription", subscriptionSettingsGetHandler(deps.Settings))
	settingsAPI.PUT("/subscription", subscriptionSettingsUpdateHandler(deps.Settings))
	settingsAPI.GET("/sources", sourceListHandler(deps.Sources))
	settingsAPI.PUT("/sources", sourceUpdateHandler(deps.Sources))

	// External player bridge installer scripts, downloaded from the Outputs settings page.
	protected.GET("/mpv-bridge/install.ps1", playerBridgeScriptHandler(mpvBridgeInstall, "install-mpv-bridge.ps1"))
	protected.GET("/mpv-bridge/uninstall.ps1", playerBridgeScriptHandler(mpvBridgeUninstall, "uninstall-mpv-bridge.ps1"))
	protected.GET("/potplayer-bridge/install.ps1", playerBridgeScriptHandler(potplayerBridgeInstall, "install-potplayer-bridge.ps1"))
	protected.GET("/potplayer-bridge/uninstall.ps1", playerBridgeScriptHandler(potplayerBridgeUninstall, "uninstall-potplayer-bridge.ps1"))

	browseLibrary := libraryBrowseHandler(deps.Library)
	protected.GET("/library/movies", browseLibrary)
	protected.GET("/library/browse", browseLibrary)
	protected.GET("/library/filter-options", libraryFilterOptionsHandler(deps.Library))
	protected.GET("/library/top-rated", libraryTopRatedHandler(deps.Library))
	protected.GET("/library/movies/:id", libraryMovieHandler(deps.Library, deps.Catalogue))
	protected.POST("/library/movies/:id/scrape", libraryMovieScrapeHandler(deps.Library))
	protected.PUT("/library/movies/:id/favorite", libraryMovieFavoriteHandler(deps.Library))
	protected.GET("/library/movies/:id/previews/:index", libraryPreviewHandler(deps.Library, deps.Metadata, deps.Images))
	subtitlesAPI := protected.Group("/library/movies/:id/subtitles")
	subtitlesAPI.GET("", subtitleListHandler(deps.Subtitles))
	subtitlesAPI.GET("/search", subtitleSearchHandler(deps.Subtitles))
	subtitlesAPI.POST("/preview", subtitlePreviewHandler(deps.Subtitles))
	subtitlesAPI.POST("", subtitleSaveHandler(deps.Subtitles))
	subtitlesAPI.DELETE("/:subtitleID", subtitleDeleteHandler(deps.Subtitles))
	subtitlesAPI.GET("/:subtitleID/cues", subtitleCuesHandler(deps.Subtitles))
	protected.POST("/library/scan", libraryScanHandler(deps.Library, deps.MediaServers))
	protected.GET("/library/scrape-failed", libraryScrapeFailedCountHandler(deps.Library))
	protected.POST("/library/scrape-failed", libraryScrapeFailedHandler(deps.Library))
	protected.GET("/library/pending", libraryPendingHandler(deps.Library))
	protected.POST("/library/rebuild", libraryRebuildHandler(deps.Library))
	protected.GET("/library/artwork/:key", libraryArtworkHandler(deps.Artwork))

	actorsAPI := protected.Group("/actors")
	{
		actorsAPI.GET("", actorListHandler(deps.Actors))
		actorsAPI.POST("/rebuild", actorRebuildHandler(deps.Actors))
		actorsAPI.GET("/:key", actorDetailHandler(deps.Actors))
		actorsAPI.GET("/:key/works", actorWorksHandler(deps.Actors))
		actorsAPI.GET("/:key/avatar", actorAvatarHandler(deps.Actors))
		actorsAPI.GET("/:key/image/:index", actorImageHandler(deps.Actors))
	}

	playAPI := protected.Group("/play")
	playAPI.GET("/start", playStartMovieHandler(deps.Play))
	playAPI.GET("/qualities", playQualitiesHandler(deps.Play))
	playAPI.DELETE("/:id", playReleaseHandler(deps.Play))
	playAPI.GET("/:id/stream/:resource", playStreamHandler(deps.Play))
	playAPI.HEAD("/:id/stream/:resource", playStreamHandler(deps.Play))
	playAPI.POST("/progress", playProgressHandler(deps.Play))

	// Builds the miyabi-mpv:// deep link used by the movie card context menu.
	protected.GET("/mpv-link", mpvLinkHandler(deps.Play, deps.STRM, deps.Subtitles, deps.Server, deps.STRMToken))

	protected.GET("/history", historyHandler(deps.Play))
	protected.DELETE("/history", historyClearHandler(deps.Play))
	protected.DELETE("/history/:movieID", historyDeleteHandler(deps.Play))

	protected.GET("/tasks", tasksHandler(deps.Tasks))
	protected.POST("/tasks/:id/retry", taskRetryHandler(deps.Tasks))
	protected.PUT("/tasks/library-control", taskLibraryControlHandler(deps.Tasks))
	protected.GET("/tasks/events", taskEventsHandler(deps.Tasks, deps.Monitor))
	protected.GET("/offline/tasks", offlineActivityHandler(deps.Offline))
	protected.POST("/offline/tasks", offlineLinkAddHandler(deps.Offline))
	protected.POST("/offline/tasks/:id/cancel", offlineControlHandler(deps.Offline, false))
	protected.POST("/offline/tasks/:id/next", offlineControlHandler(deps.Offline, true))

	subscriptionsAPI := protected.Group("/subscriptions")
	subscriptionsAPI.GET("", subscriptionListHandler(deps.Monitor))
	subscriptionsAPI.GET("/targets", subscriptionTargetsHandler(deps.Monitor))
	subscriptionsAPI.POST("", subscriptionCreateHandler(deps.Monitor))
	subscriptionsAPI.PATCH("/:id", subscriptionUpdateHandler(deps.Monitor))
	subscriptionsAPI.DELETE("/:id", subscriptionRemoveHandler(deps.Monitor))
	subscriptionsAPI.GET("/actors/feed", subscriptionActorFeedHandler(deps.Monitor))
	subscriptionsAPI.GET("/actors/:id/feed", subscriptionActorFeedHandler(deps.Monitor))

	protected.GET("/discover/movies", discoverBrowseHandler(deps.Catalogue))
	protected.GET("/discover/search", discoverSearchHandler(deps.Catalogue))
	protected.GET("/discover/tags", discoverTagsHandler(deps.Catalogue))
	protected.POST("/discover/movie-states", discoverMovieStatesHandler(deps.Catalogue))
	protected.GET("/discover/viewed", discoverViewedHandler(deps.Library))
	protected.POST("/discover/viewed", discoverAddViewedHandler(deps.Library))
	protected.GET("/discover/movies/:id", discoverMovieHandler(deps.Catalogue))
	protected.GET("/discover/movies/:id/magnets", discoverMagnetsHandler(deps.Catalogue))
	protected.POST("/discover/movies/:id/offline", offlineAddHandler(deps.Offline))
	protected.GET("/image", imageHandler(deps.Catalogue, deps.Images, deps.ImageSigner))

	panAPI := protected.Group("/pan")
	panAPI.GET("/accounts", panAccountsHandler(deps.Drive))
	panAPI.GET("/accounts/:accountID", panAccountStatusHandler(deps.Drive))
	panAPI.GET("/accounts/:accountID/files", panAccountFilesHandler(deps.Drive))
	panAPI.PUT("/accounts/:accountID/mounts", panAccountSetMountsHandler(deps.Drive))
	panAPI.DELETE("/accounts/:accountID/mounts", panAccountClearMountsHandler(deps.Drive))
	panAPI.DELETE("/accounts/:accountID", panAccountDisconnectHandler(deps.Drive))
	panAPI.POST("/:provider/login", panBeginLoginHandler(deps.Drive))
	panAPI.GET("/:provider/login/:id", panLoginStatusHandler(deps.Drive))

	registerEmbyCompatRoutes(router, deps, loginLimiter)

	if deps.Frontend != nil {
		installFrontend(router, deps.Frontend)
	}
	return router
}

// Vite's default output names contain an eight-character content hash.
var hashedFrontendAsset = regexp.MustCompile(`^assets/.+-[A-Za-z0-9_-]{8}\.[^/]+$`)

func installFrontend(router *gin.Engine, frontend fs.FS) {
	fileServer := http.FileServer(http.FS(frontend))
	indexHTML, indexErr := fs.ReadFile(frontend, "index.html")
	serveIndex := func(c *gin.Context) {
		if indexErr != nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		http.ServeContent(c.Writer, c.Request, "index.html", time.Time{}, bytes.NewReader(indexHTML))
	}
	router.NoRoute(func(c *gin.Context) {
		if c.Request.URL.Path == "/api" || strings.HasPrefix(c.Request.URL.Path, "/api/") ||
			isEmbyCompatPath(c.Request.URL.Path) {
			c.Error(domain.E(domain.KindNotFound, "请求的接口不存在", nil))
			return
		}
		c.Header("Cache-Control", "no-cache")
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Header("Allow", "GET, HEAD")
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}

		requestedPath := strings.TrimSuffix(strings.TrimPrefix(c.Request.URL.Path, "/"), "/")
		if requestedPath == "" || requestedPath == "index.html" {
			serveIndex(c)
			return
		}
		if !fs.ValidPath(requestedPath) {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		if info, err := fs.Stat(frontend, requestedPath); err == nil {
			if info.IsDir() {
				c.AbortWithStatus(http.StatusNotFound)
				return
			}
			if hashedFrontendAsset.MatchString(requestedPath) {
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
			}
			fileServer.ServeHTTP(c.Writer, c.Request)
			return
		}
		// Missing assets must not receive an HTML response or immutable caching.
		if requestedPath == "assets" || strings.HasPrefix(requestedPath, "assets/") || path.Ext(requestedPath) != "" {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}

		serveIndex(c)
	})
}

// maxRequestBodySize bounds JSON request bodies. Media streams are GET/HEAD and
// are unaffected; every other route binds small metadata payloads.
const maxRequestBodySize = 1 << 20

func requestBodyLimitMiddleware(max int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, max)
		}
		c.Next()
	}
}

func forwardedHTTPS(proxies []string) gin.HandlerFunc {
	prefixes := make([]netip.Prefix, 0, len(proxies))
	for _, proxy := range proxies {
		if addr, err := netip.ParseAddr(proxy); err == nil {
			addr = addr.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
		} else if prefix, err := netip.ParsePrefix(proxy); err == nil {
			if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
				prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
			}
			prefixes = append(prefixes, prefix)
		}
	}
	return func(c *gin.Context) {
		if len(prefixes) == 0 || !strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
			return
		}
		peer, err := netip.ParseAddr(c.RemoteIP())
		if err != nil {
			return
		}
		for _, prefix := range prefixes {
			if prefix.Contains(peer.Unmap()) {
				c.Set("forwardedHTTPS", true)
				return
			}
		}
	}
}

func isHTTPS(c *gin.Context) bool {
	return c.Request.TLS != nil || c.GetBool("forwardedHTTPS")
}

func securityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Next()
	}
}
