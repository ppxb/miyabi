package javdb

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
)

const (
	appVersion       = "official"
	appVersionNumber = "1.9.44"
	userAgent        = "Dart/3.14 (dart:io)"
	defaultLanguage  = "zh-TW"
	defaultTimeout   = 20 * time.Second
	defaultRate      = 2.0
	defaultBurst     = 1
)

// apiBaseURL is the only JavDB host used for the App API and public pages.
// It is a variable so tests can point the fixed-host client at a local server.
var apiBaseURL = "https://javdb.com"

// Options configures the JavDB App API client. Account credentials are
// optional and only used for category browsing.
type Options struct {
	DeviceUUID string
	Device     DeviceCredentials
	Proxy      *netx.ProxyManager
	Timeout    time.Duration
}

// DeviceCredentials are issued by JavDB when registering an App API device.
type DeviceCredentials struct {
	DeviceID     string `json:"device_id"`
	DeviceSecret string `json:"device_secret"`
}

// APIError is returned when JavDB responds with success: 0.
type APIError struct {
	Action  string
	Message string
}

func (e *APIError) Error() string {
	if e.Action == "" && e.Message == "" {
		return "JavDB API error"
	}
	if e.Action == "" {
		return e.Message
	}
	if e.Message == "" {
		return e.Action
	}
	return fmt.Sprintf("%s: %s", e.Action, e.Message)
}

func (e *APIError) DomainKind() domain.Kind { return domain.KindUpstream }

func (e *APIError) PublicMessage() string {
	if !strings.ContainsFunc(e.Message, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		return "JavDB 返回了错误"
	}
	return "JavDB 返回了错误：" + e.Message
}

// HTTPError is returned for a non-success HTTP status.
type HTTPError struct {
	StatusCode int
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("JavDB returned HTTP %d", e.StatusCode)
}

func (e *HTTPError) DomainKind() domain.Kind { return domain.KindUpstream }

func (e *HTTPError) Retryable() bool {
	return (&domain.HTTPError{StatusCode: e.StatusCode}).Retryable()
}
func (e *HTTPError) RetryWait() time.Duration { return e.RetryAfter }

func (e *HTTPError) PublicMessage() string {
	if e.StatusCode == 429 {
		return "JavDB 请求过于频繁，请稍后重试"
	}
	return fmt.Sprintf("JavDB 服务异常（HTTP %d），请稍后重试", e.StatusCode)
}
