package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/javdb"
	"github.com/ppxb/miyabi/internal/maintenance"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/offline"
	"github.com/ppxb/miyabi/internal/pan"
)

type publicError struct{ message string }

func (err *publicError) Error() string         { return "internal detail: " + err.message }
func (err *publicError) PublicMessage() string { return err.message }

// proxyValidationError returns the real error produced by netx for a proxy
// URL without a scheme, so the test pins the wire-level contract of that path.
func proxyValidationError() error {
	_, err := netx.NewProxyManager(netx.ProxyConfig{Enabled: true, URL: "127.0.0.1"})
	return err
}

func errorRouter(handler gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(errorMiddleware(slog.New(slog.NewTextHandler(io.Discard, nil))))
	router.GET("/probe", handler)
	return router
}

func TestBindingErrorsHavePublicMessages(t *testing.T) {
	router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	for _, test := range []struct{ method, path, body, message string }{
		{http.MethodGet, "/api/subscriptions?limit=101", "", "请求参数超出允许范围"},
		{http.MethodGet, "/api/subscriptions?kind=unknown", "", "请求参数值不合法"},
		{http.MethodGet, "/api/library/movies/abc", "", "请求参数类型不正确"},
		{http.MethodPost, "/api/subscriptions", `{}`, "缺少必填参数"},
		{http.MethodPost, "/api/subscriptions", `{"kind":1}`, "请求参数类型不正确"},
		{http.MethodPost, "/api/subscriptions", `{`, "请求数据格式不正确"},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(test.method, test.path, strings.NewReader(test.body)))
		if response.Code != http.StatusBadRequest || response.Body.String() != `{"error":"`+test.message+`"}` {
			t.Errorf("%s: status=%d body=%s", test.path, response.Code, response.Body)
		}
	}
}

func TestExternalMediaRoutesRequireAccessBeforeBinding(t *testing.T) {
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""), STRMToken: t.Name(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	for _, path := range []string{"/api/subtitle-file/invalid", "/api/play-local/123", "/api/strm/play/123/file.mp4"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusUnauthorized || response.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: status=%d cache=%q", path, response.Code, response.Header().Get("Cache-Control"))
		}
	}
}

func TestRequestBaseRespectsTrustedProxies(t *testing.T) {
	router := gin.New()
	router.GET("/", forwardedHTTPS([]string{"192.0.2.1", "2001:db8::/64", "::ffff:198.51.100.0/120"}), func(c *gin.Context) {
		c.String(http.StatusOK, requestBase(c, c.Query("origin"), c.Query("public")))
	})
	for _, test := range []struct{ scheme, peer, proto, want string }{
		{"http", "192.0.2.1:80", "https", "https"},
		{"http", "[2001:db8::1]:80", "https", "https"},
		{"http", "198.51.100.1:80", "https", "https"},
		{"http", "192.0.2.2:80", "https", "http"},
		{"http", "192.0.2.1:80", "http", "http"},
		{"https", "192.0.2.2:80", "http", "https"},
	} {
		request := httptest.NewRequest(http.MethodGet, test.scheme+"://example.org/", nil)
		request.RemoteAddr = test.peer
		request.Header.Set("X-Forwarded-Proto", test.proto)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Body.String() != test.want+"://example.org" {
			t.Errorf("%s: got %s, expected %s", test.peer, response.Body, test.want)
		}
	}
}

func TestRequestBaseUsesReachableBaseForLoopbackRequests(t *testing.T) {
	router := gin.New()
	router.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, requestBase(c, c.Query("origin"), c.Query("public")))
	})
	for _, test := range []struct {
		name, target, origin, public, want string
	}{
		{"loopback host uses configured public URL", "http://127.0.0.1:8080/", "", "http://192.168.1.50:8080/", "http://192.168.1.50:8080"},
		{"browser origin wins behind a rewriting proxy", "http://127.0.0.1:8080/", "https://miyabi.example.com", "http://192.168.1.50:8080", "https://miyabi.example.com"},
		{"loopback origin falls back to public URL", "http://127.0.0.1:8080/", "http://localhost:8080", "http://192.168.1.50:8080", "http://192.168.1.50:8080"},
		{"invalid origin is ignored", "http://127.0.0.1:8080/", "javascript:alert(1)", "http://192.168.1.50:8080", "http://192.168.1.50:8080"},
		{"reachable host keeps the request host", "http://192.168.1.50:8080/", "", "", "http://192.168.1.50:8080"},
		{"ipv6 loopback falls back to public URL", "http://[::1]:8080/", "", "http://192.168.1.50:8080", "http://192.168.1.50:8080"},
	} {
		t.Run(test.name, func(t *testing.T) {
			query := neturl.Values{}
			if test.origin != "" {
				query.Set("origin", test.origin)
			}
			if test.public != "" {
				query.Set("public", test.public)
			}
			target := test.target
			if encoded := query.Encode(); encoded != "" {
				target += "?" + encoded
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
			if response.Body.String() != test.want {
				t.Fatalf("got %q, want %q", response.Body.String(), test.want)
			}
		})
	}
}

func TestErrorMiddlewareMapsDomainErrorsToStatusAndMessage(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		err     error
		status  int
		message string
		code    string
	}{
		{name: "bad request wrapper", err: badRequest(errors.New("page must be positive")), status: http.StatusBadRequest, message: "page must be positive"},
		{name: "outer classification wins", err: badRequest(domain.E(domain.KindConflict, "参数冲突", nil)), status: http.StatusBadRequest, message: "参数冲突"},
		{name: "login rate limit", err: ErrTooManyLoginAttempts, status: http.StatusTooManyRequests, message: ErrTooManyLoginAttempts.PublicMessage()},
		{name: "media directory required", err: drive.ErrMediaDirectoryRequired, status: http.StatusBadRequest, message: drive.ErrMediaDirectoryRequired.PublicMessage(), code: "PAN_DIRECTORY_REQUIRED"},
		{name: "magnet not found", err: fmt.Errorf("add: %w", offline.ErrMagnetNotFound), status: http.StatusBadRequest, message: offline.ErrMagnetNotFound.PublicMessage()},
		{name: "invalid proxy", err: proxyValidationError(), status: http.StatusBadRequest, message: "代理配置无效: 代理地址必须包含协议（如 http://）与主机地址"},
		{name: "cache busy", err: maintenance.ErrCacheBusy, status: http.StatusConflict, message: maintenance.ErrCacheBusy.PublicMessage()},
		{name: "file missing", err: fmt.Errorf("影片文件不存在，请重新扫描: %w", fs.ErrNotExist), status: http.StatusNotFound, message: "资源不存在"},
		{name: "custom not found message preserved", err: domain.E(domain.KindNotFound, "影片不在当前媒体库中", &ent.NotFoundError{}), status: http.StatusNotFound, message: "影片不在当前媒体库中"},
		{name: "bare ent not found uses canonical message", err: fmt.Errorf("load movie: %w", &ent.NotFoundError{}), status: http.StatusNotFound, message: "资源不存在"},
		{name: "pan unauthorized", err: fmt.Errorf("list: %w", pan.ErrUnauthorized), status: http.StatusUnauthorized, message: pan.ErrUnauthorized.PublicMessage(), code: "PAN_UNAUTHORIZED"},
		{name: "source changed", err: fmt.Errorf("submit: %w", drive.ErrSourceChanged), status: http.StatusConflict, message: drive.ErrSourceChanged.PublicMessage(), code: "PAN_SOURCE_CHANGED"},
		{name: "access password", err: ErrAccessPassword, status: http.StatusUnauthorized, message: ErrAccessPassword.PublicMessage()},
		{name: "upstream gateway error", err: domain.E(domain.KindUpstream, "上游服务异常", errors.New("javdb timeout")), status: http.StatusBadGateway, message: "上游服务异常"},

		{name: "javdb api error", err: fmt.Errorf("get JavDB movie detail: %w", &javdb.APIError{Action: "movie", Message: "not found"}), status: http.StatusBadGateway, message: "JavDB 返回了错误"},
		{name: "javdb http error", err: fmt.Errorf("search JavDB: %w", &javdb.HTTPError{StatusCode: 503}), status: http.StatusBadGateway, message: "JavDB 服务异常（HTTP 503），请稍后重试"},
		{name: "javdb captcha required", err: fmt.Errorf("browse JavDB: %w", javdb.ErrCaptchaRequired), status: http.StatusUnauthorized, message: javdb.ErrCaptchaRequired.PublicMessage(), code: "JAVDB_CAPTCHA_REQUIRED"},
		{name: "public message wins", err: fmt.Errorf("wrapped: %w", &publicError{message: "115 说明文案"}), status: http.StatusInternalServerError, message: "115 说明文案"},
		{name: "unknown error masked", err: errors.New("UNIQUE constraint failed: movies.code"), status: http.StatusInternalServerError, message: "内部服务错误"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			router := errorRouter(func(c *gin.Context) { c.Error(scenario.err) })
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/probe", nil))
			if response.Code != scenario.status {
				t.Fatalf("status = %d, want %d; body = %s", response.Code, scenario.status, response.Body)
			}
			var body struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("body is not JSON: %v\n%s", err, response.Body)
			}
			if body.Code != scenario.code {
				t.Fatalf("code = %q, want %q", body.Code, scenario.code)
			}
			if body.Error != scenario.message {
				t.Fatalf("message = %q, want %q", body.Error, scenario.message)
			}
		})
	}
}

func TestRequestLoggingKeepsErrorChainAndPublicResponse(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantMsg    string
		wantLevel  string
		wantKind   string
		wantCause  string
	}{
		{
			name:       "4xx error logs warn and cause",
			err:        domain.E(domain.KindInvalid, "客户端参数无效", errors.New("内部校验细节: id 不合法")),
			wantStatus: http.StatusBadRequest,
			wantMsg:    "客户端参数无效",
			wantLevel:  "WARN",
			wantKind:   "invalid",
			wantCause:  "内部校验细节: id 不合法",
		},
		{
			name:       "5xx error logs error and cause",
			err:        fmt.Errorf("load movie: %w", domain.E(domain.KindUpstream, "上游网关异常", errors.New("连接超时: dial tcp 1.2.3.4:443"))),
			wantStatus: http.StatusBadGateway,
			wantMsg:    "上游网关异常",
			wantLevel:  "ERROR",
			wantKind:   "upstream",
			wantCause:  "连接超时: dial tcp 1.2.3.4:443",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

			router := NewRouter(Dependencies{Logger: logger, Access: NewAccessGateService("", "")})
			router.GET("/probe", func(c *gin.Context) { c.Error(tc.err) })

			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/probe", nil))

			if response.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, tc.wantStatus)
			}
			var body struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("response body not json: %v", err)
			}
			if body.Error != tc.wantMsg {
				t.Fatalf("body error = %q, want %q", body.Error, tc.wantMsg)
			}

			logOutput := logBuf.String()
			if strings.Count(logOutput, tc.wantCause) != 1 {
				t.Fatalf("cause should appear once: %s", logOutput)
			}
			records := readLogRecords(t, logBuf.Bytes())
			if len(records) != 1 {
				t.Fatalf("log count = %d, want one request record", len(records))
			}
			record := records[0]
			if record["level"] != tc.wantLevel || record["kind"] != tc.wantKind || record["error"] != tc.err.Error() ||
				record["msg"] != "request failed" || record["cause"] != nil {
				t.Fatalf("unexpected diagnostic fields: %v", record)
			}
			requestLog, responseLog := record["request"].(map[string]any), record["response"].(map[string]any)
			if requestLog["method"] != http.MethodGet || requestLog["path"] != "/probe" || responseLog["status"] != float64(tc.wantStatus) ||
				responseLog["latency"] == nil || record["id"] != response.Header().Get("X-Request-Id") || record["id"] == "" {
				t.Fatalf("missing request metadata: %v", record)
			}
			if strings.Contains(response.Body.String(), tc.wantCause) {
				t.Fatalf("response body leaked cause %q: %s", tc.wantCause, response.Body.String())
			}
		})
	}
}

func TestRecoveryUsesStandardErrorBody(t *testing.T) {
	router := NewRouter(Dependencies{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Access: NewAccessGateService("", ""),
	})
	router.GET("/panic-test", func(*gin.Context) { panic("boom") })

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/panic-test", nil))
	var body struct {
		Error string `json:"error"`
	}
	if response.Code != http.StatusInternalServerError || json.Unmarshal(response.Body.Bytes(), &body) != nil || body.Error != "内部服务错误" {
		t.Fatalf("status = %d body = %s", response.Code, response.Body)
	}
}

func TestErrorMiddlewareSkipsWrittenResponsesAndCanceledRequests(t *testing.T) {
	t.Run("written response is kept", func(t *testing.T) {
		router := errorRouter(func(c *gin.Context) {
			c.JSON(http.StatusAccepted, gin.H{"ok": true})
			c.Error(errors.New("late failure"))
		})
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/probe", nil))
		if response.Code != http.StatusAccepted || response.Body.String() != `{"ok":true}` {
			t.Fatalf("response = %d %s", response.Code, response.Body)
		}
	})
	t.Run("client cancellation becomes 499", func(t *testing.T) {
		router := errorRouter(func(c *gin.Context) { c.Error(fmt.Errorf("stream: %w", context.Canceled)) })
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/probe", nil).WithContext(ctx))
		if response.Code != statusClientClosedRequest || response.Body.Len() != 0 {
			t.Fatalf("response = %d %s", response.Code, response.Body)
		}
	})
	t.Run("canceled error on a live request is a server failure", func(t *testing.T) {
		router := errorRouter(func(c *gin.Context) { c.Error(context.Canceled) })
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/probe", nil))
		if response.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", response.Code)
		}
	})
}
