package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/embycompat"
)

type EmbyCompatManager interface {
	Enabled() bool
	Settings() embycompat.Settings
	UpdateSettings(context.Context, embycompat.SettingsUpdate) (embycompat.Settings, error)
	Authenticate(string, string, embycompat.DeviceInfo) (embycompat.AuthResult, error)
	VerifyToken(string) bool
	PublicUser() embycompat.User
	PublicSystemInfo() embycompat.PublicSystemInfo
	SystemInfo() embycompat.SystemInfo
	Views() embycompat.ItemQueryResult
	Items(context.Context, embycompat.ItemsQuery) (embycompat.ItemQueryResult, error)
	Item(context.Context, string) (embycompat.Item, error)
	Person(context.Context, string) (embycompat.Item, error)
	Latest(context.Context, int) ([]embycompat.Item, error)
	Resume(context.Context, int, int) (embycompat.ItemQueryResult, error)
	Image(context.Context, string, string) ([]byte, error)
	PersonImage(context.Context, string, string) ([]byte, error)
	PlaybackInfo(context.Context, int, string, string) (embycompat.PlaybackInfo, error)
	StreamFile(context.Context, int, string) (string, bool, error)
	SaveProgress(context.Context, int, int64, string) error
	MarkPlayed(context.Context, int, bool) (embycompat.UserItemData, error)
}

const embyTokenContextKey = "miyabi.embyToken"

func embyRequestToken(c *gin.Context) string {
	for _, key := range []string{"api_key", "api-key"} {
		if token := strings.TrimSpace(c.Query(key)); token != "" {
			return token
		}
	}
	for _, header := range []string{"X-Emby-Token", "X-MediaBrowser-Token"} {
		if token := strings.TrimSpace(c.GetHeader(header)); token != "" {
			return token
		}
	}
	for _, header := range []string{c.GetHeader("X-Emby-Authorization"), c.GetHeader("Authorization")} {
		header = strings.TrimSpace(header)
		if header == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(header), "bearer ") {
			if token := strings.TrimSpace(header[len("bearer "):]); token != "" {
				return token
			}
			continue
		}
		if info := embycompat.ParseAuthorization(header); info.Token != "" {
			return info.Token
		}
	}
	return ""
}

func embyEnabledMiddleware(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !manager.Enabled() {
			c.Error(domain.E(domain.KindNotFound, "内置 Emby 服务未启用", nil))
			c.Abort()
			return
		}
		c.Next()
	}
}

func builtinEmbySettingsHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) { respond(c, manager.Settings(), nil) }
}

func builtinEmbySettingsUpdateHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		input, ok := bindJSON[struct {
			Enabled  bool   `json:"enabled"`
			Username string `json:"username" binding:"max=120"`
			Password string `json:"password" binding:"max=256"`
		}](c)
		if !ok {
			return
		}
		settings, err := manager.UpdateSettings(c.Request.Context(), embycompat.SettingsUpdate{
			Enabled:  input.Enabled,
			Username: input.Username,
			Password: input.Password,
		})
		respond(c, settings, err)
	}
}

func embyAuthMiddleware(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := embyRequestToken(c)
		if token == "" || !manager.VerifyToken(token) {
			c.Error(domain.E(domain.KindUnauthorized, "Emby 鉴权失败，请重新登录", nil))
			c.Abort()
			return
		}
		c.Set(embyTokenContextKey, token)
		c.Next()
	}
}

func embyLoginHandler(manager EmbyCompatManager, limiter *loginRateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := "emby:" + c.ClientIP()
		attempt, err := limiter.begin(key)
		if err != nil {
			c.Error(err)
			return
		}
		result := loginNotVerified
		defer func() { limiter.finish(key, attempt, result) }()

		var input struct {
			Username string `json:"Username"`
			Password string `json:"Password"`
			Pw       string `json:"Pw"`
		}
		if err := c.ShouldBindJSON(&input); err != nil {
			c.Error(bindingError(err))
			return
		}
		password := input.Password
		if password == "" {
			password = input.Pw
		}
		device := embycompat.ParseAuthorization(c.GetHeader("X-Emby-Authorization"))
		if device.Client == "" && device.Device == "" && device.DeviceID == "" {
			device = embycompat.ParseAuthorization(c.GetHeader("Authorization"))
		}
		auth, err := manager.Authenticate(input.Username, password, device)
		if err != nil {
			result = loginFailed
			c.Error(err)
			return
		}
		result = loginSucceeded
		c.JSON(http.StatusOK, auth)
	}
}

func embyPublicSystemInfoHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) { c.JSON(http.StatusOK, manager.PublicSystemInfo()) }
}

func embySystemInfoHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) { c.JSON(http.StatusOK, manager.SystemInfo()) }
}

func embyPingHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte("Emby Server"))
	}
}

func embyBrandingHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"LoginDisclaimer": "", "CustomCss": ""})
	}
}

func embyPublicUsersHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) { c.JSON(http.StatusOK, []embycompat.User{manager.PublicUser()}) }
}

func embyUserHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) { c.JSON(http.StatusOK, manager.PublicUser()) }
}

func embyUsersHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) { c.JSON(http.StatusOK, []embycompat.User{manager.PublicUser()}) }
}

func embyViewsHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) { c.JSON(http.StatusOK, manager.Views()) }
}

func embyItemsQuery(c *gin.Context) embycompat.ItemsQuery {
	start, _ := strconv.Atoi(c.Query("StartIndex"))
	limit, _ := strconv.Atoi(c.Query("Limit"))
	personIDs := append(c.QueryArray("PersonIds"), c.QueryArray("PersonId")...)
	return embycompat.ItemsQuery{
		SearchTerm:       c.Query("SearchTerm"),
		SortBy:           c.Query("SortBy"),
		SortOrder:        c.Query("SortOrder"),
		StartIndex:       max(start, 0),
		Limit:            limit,
		IncludeItemTypes: c.QueryArray("IncludeItemTypes"),
		PersonIDs:        personIDs,
		ParentID:         c.Query("ParentId"),
	}
}

func embyItemsHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := manager.Items(c.Request.Context(), embyItemsQuery(c))
		if err != nil {
			c.Error(err)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

func embyItemHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		item, err := manager.Item(c.Request.Context(), c.Param("itemID"))
		if err != nil {
			c.Error(err)
			return
		}
		c.JSON(http.StatusOK, item)
	}
}

func embyResumeHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		start, _ := strconv.Atoi(c.Query("StartIndex"))
		limit, _ := strconv.Atoi(c.Query("Limit"))
		result, err := manager.Resume(c.Request.Context(), start, limit)
		if err != nil {
			c.Error(err)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

func embyLatestHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit, _ := strconv.Atoi(c.Query("Limit"))
		items, err := manager.Latest(c.Request.Context(), limit)
		if err != nil {
			c.Error(err)
			return
		}
		c.JSON(http.StatusOK, items)
	}
}

func embyMovieID(raw string) (int, error) {
	id, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || id <= 0 {
		return 0, domain.E(domain.KindNotFound, "影片不存在", nil)
	}
	return id, nil
}

func embyItemImageHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		itemID := strings.TrimSpace(c.Param("itemID"))
		if itemID == "" {
			itemID = strings.TrimSpace(c.Param("personID"))
		}
		body, err := manager.Image(c.Request.Context(), itemID, c.Param("imageType"))
		if err != nil {
			c.Error(err)
			return
		}
		writeCachedImage(c, body, http.DetectContentType(body), 86400)
	}
}

func embyPersonHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		item, err := manager.Person(c.Request.Context(), c.Param("personID"))
		if err != nil {
			c.Error(err)
			return
		}
		c.JSON(http.StatusOK, item)
	}
}

func embyPersonImageHandler(manager EmbyCompatManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		body, err := manager.PersonImage(c.Request.Context(), c.Param("personID"), c.Param("imageType"))
		if err != nil {
			c.Error(err)
			return
		}
		writeCachedImage(c, body, http.DetectContentType(body), 86400)
	}
}

func embyPlaybackInfoHandler(manager EmbyCompatManager, server ServerSettings) gin.HandlerFunc {
	return func(c *gin.Context) {
		movieID, err := embyMovieID(c.Param("itemID"))
		if err != nil {
			c.Error(err)
			return
		}
		token, _ := c.Get(embyTokenContextKey)
		tokenText, _ := token.(string)
		info, err := manager.PlaybackInfo(c.Request.Context(), movieID, embyStreamBase(c, server), tokenText)
		if err != nil {
			c.Error(err)
			return
		}
		c.JSON(http.StatusOK, info)
	}
}

func embyStreamBase(c *gin.Context, server ServerSettings) string {
	if server != nil {
		if base := strings.TrimRight(strings.TrimSpace(server.PublicURL()), "/"); base != "" {
			return base
		}
	}
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host
}

type embyPlaybackReport struct {
	ItemId        string `json:"ItemId"`
	MediaSourceId string `json:"MediaSourceId"`
	PositionTicks int64  `json:"PositionTicks"`
	PlaySessionId string `json:"PlaySessionId,omitempty"`
	IsPaused      *bool  `json:"IsPaused,omitempty"`
	PlayMethod    string `json:"PlayMethod,omitempty"`
}

func embyProgress(c *gin.Context) (itemID int, ticks int64, fileRef string) {
	fileRef = strings.TrimSpace(c.Query("MediaSourceId"))
	if value := strings.TrimSpace(c.Query("PositionTicks")); value != "" {
		ticks, _ = strconv.ParseInt(value, 10, 64)
	}
	if c.Request.Method != http.MethodGet {
		var report embyPlaybackReport
		if err := c.ShouldBindJSON(&report); err == nil {
			if ticks == 0 {
				ticks = report.PositionTicks
			}
			if strings.TrimSpace(report.MediaSourceId) != "" {
				fileRef = strings.TrimSpace(report.MediaSourceId)
			}
			if report.ItemId != "" {
				if id, err := strconv.Atoi(strings.TrimSpace(report.ItemId)); err == nil {
					itemID = id
				}
			}
		}
	}
	if raw := c.Param("itemID"); raw != "" {
		if id, err := strconv.Atoi(raw); err == nil {
			itemID = id
		}
	}
	return itemID, ticks, fileRef
}

func embySaveProgress(manager EmbyCompatManager, save bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if save {
			itemID, ticks, fileRef := embyProgress(c)
			if itemID > 0 && ticks > 0 {
				if err := manager.SaveProgress(c.Request.Context(), itemID, ticks, fileRef); err != nil {
					c.Error(err)
					return
				}
			}
		}
		c.Status(http.StatusNoContent)
	}
}

func embyNoContentHandler() gin.HandlerFunc {
	return func(c *gin.Context) { c.Status(http.StatusNoContent) }
}

func embyPlayedHandler(manager EmbyCompatManager, played bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		movieID, err := embyMovieID(c.Param("itemID"))
		if err != nil {
			c.Error(err)
			return
		}
		data, err := manager.MarkPlayed(c.Request.Context(), movieID, played)
		if err != nil {
			c.Error(err)
			return
		}
		c.JSON(http.StatusOK, data)
	}
}

func embyStreamHandler(manager EmbyCompatManager, play PlayManager, relay STRMRelay) gin.HandlerFunc {
	return func(c *gin.Context) {
		movieID, err := embyMovieID(c.Param("itemID"))
		if err != nil {
			c.Error(err)
			return
		}
		fileRef, local, err := manager.StreamFile(c.Request.Context(), movieID, c.Query("MediaSourceId"))
		if err != nil {
			c.Error(err)
			return
		}
		if local {
			serveLocalStream(c, play, fileRef)
			return
		}
		serveSTRMStream(c, relay, fileRef)
	}
}

func registerEmbyCompatRoutes(router *gin.Engine, deps Dependencies, limiter *loginRateLimiter) {
	manager := deps.EmbyCompat
	if manager == nil {
		return
	}
	for _, prefix := range []string{"", "/emby"} {
		root := router.Group(prefix, embyEnabledMiddleware(manager))
		public := root.Group("", noStore())
		public.GET("/System/Info/Public", embyPublicSystemInfoHandler(manager))
		public.GET("/System/Ping", embyPingHandler())
		public.POST("/System/Ping", embyPingHandler())
		public.POST("/Users/AuthenticateByName", embyLoginHandler(manager, limiter))
		public.GET("/Users/Public", embyPublicUsersHandler(manager))
		public.GET("/Branding/Configuration", embyBrandingHandler())

		auth := root.Group("", noStore(), embyAuthMiddleware(manager))
		auth.GET("/System/Info", embySystemInfoHandler(manager))
		auth.GET("/Users/Me", embyUserHandler(manager))
		auth.GET("/Users", embyUsersHandler(manager))
		auth.GET("/Users/:userID", embyUserHandler(manager))
		auth.GET("/Users/:userID/Views", embyViewsHandler(manager))
		auth.GET("/Users/:userID/Items", embyItemsHandler(manager))
		auth.GET("/Users/:userID/Items/Resume", embyResumeHandler(manager))
		auth.GET("/Users/:userID/Items/Latest", embyLatestHandler(manager))
		auth.GET("/Users/:userID/Items/:itemID", embyItemHandler(manager))
		auth.GET("/Users/:userID/Items/:itemID/Images/:imageType", embyItemImageHandler(manager))
		auth.GET("/Users/:userID/Items/:itemID/Images/:imageType/:index", embyItemImageHandler(manager))
		auth.GET("/Users/:userID/Items/:itemID/PlaybackInfo", embyPlaybackInfoHandler(manager, deps.Server))
		auth.POST("/Users/:userID/Items/:itemID/PlaybackInfo", embyPlaybackInfoHandler(manager, deps.Server))
		auth.POST("/Users/:userID/PlayingItems/:itemID", embySaveProgress(manager, false))
		auth.POST("/Users/:userID/PlayingItems/:itemID/Progress", embySaveProgress(manager, true))
		auth.DELETE("/Users/:userID/PlayingItems/:itemID", embySaveProgress(manager, true))
		auth.POST("/Users/:userID/PlayedItems/:itemID", embyPlayedHandler(manager, true))
		auth.DELETE("/Users/:userID/PlayedItems/:itemID", embyPlayedHandler(manager, false))

		auth.GET("/Persons/:personID", embyPersonHandler(manager))
		auth.GET("/Persons/:personID/Images/:imageType", embyPersonImageHandler(manager))
		auth.GET("/Persons/:personID/Images/:imageType/:index", embyPersonImageHandler(manager))

		auth.GET("/Items", embyItemsHandler(manager))
		auth.GET("/Items/Resume", embyResumeHandler(manager))
		auth.GET("/Items/Latest", embyLatestHandler(manager))
		auth.GET("/Items/:itemID", embyItemHandler(manager))
		auth.GET("/Items/:itemID/Images/:imageType", embyItemImageHandler(manager))
		auth.GET("/Items/:itemID/Images/:imageType/:index", embyItemImageHandler(manager))
		auth.GET("/Items/:itemID/PlaybackInfo", embyPlaybackInfoHandler(manager, deps.Server))
		auth.POST("/Items/:itemID/PlaybackInfo", embyPlaybackInfoHandler(manager, deps.Server))

		stream := embyStreamHandler(manager, deps.Play, deps.STRM)
		auth.GET("/Videos/:itemID/:filename", stream)
		auth.HEAD("/Videos/:itemID/:filename", stream)

		auth.POST("/Sessions/Playing", embySaveProgress(manager, false))
		auth.POST("/Sessions/Playing/Progress", embySaveProgress(manager, true))
		auth.POST("/Sessions/Playing/Stopped", embySaveProgress(manager, true))
		auth.POST("/Sessions/Playing/Ping", embyNoContentHandler())
		auth.POST("/Sessions/Capabilities", embyNoContentHandler())
		auth.POST("/Sessions/Capabilities/Full", embyNoContentHandler())
	}
}

func isEmbyCompatPath(path string) bool {
	if path == "/emby" || strings.HasPrefix(path, "/emby/") {
		return true
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	switch first {
	case "System", "Users", "Items", "Videos", "Sessions", "Branding", "Persons",
		"Shows", "Movies", "Genres", "Playback", "Devices", "DisplayPreferences",
		"UserViews", "Library", "LiveTv", "Notifications", "ActivityLog":
		return true
	default:
		return false
	}
}
