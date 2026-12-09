package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/javdb"
	"github.com/ppxb/miyabi/internal/pan"
	sloggin "github.com/samber/slog-gin"
)

// 499 distinguishes requests abandoned by the caller from server failures.
const statusClientClosedRequest = 499

// codedError adds a machine-readable code to the standard error response.
type codedError interface {
	Error() string
	Code() string
}

type requestError struct {
	err error
}

func (err *requestError) Error() string {
	return err.err.Error()
}

func (err *requestError) Unwrap() error {
	return err.err
}

func (err *requestError) DomainKind() domain.Kind {
	return domain.KindInvalid
}

func (err *requestError) PublicMessage() string {
	var public interface{ PublicMessage() string }
	if errors.As(err.err, &public) {
		if msg := public.PublicMessage(); msg != "" {
			return msg
		}
	}
	if err.err != nil && err.err.Error() != "" {
		return err.err.Error()
	}
	return "请求参数无效"
}

func badRequest(err error) error {
	return &requestError{err: err}
}

func httpStatusForKind(kind domain.Kind) int {
	switch kind {
	case domain.KindInvalid:
		return http.StatusBadRequest
	case domain.KindUnauthorized:
		return http.StatusUnauthorized
	case domain.KindNotFound:
		return http.StatusNotFound
	case domain.KindConflict, domain.KindBusy:
		return http.StatusConflict
	case domain.KindRateLimited:
		return http.StatusTooManyRequests
	case domain.KindUpstream:
		return http.StatusBadGateway
	case domain.KindCanceled:
		return statusClientClosedRequest
	default:
		return http.StatusInternalServerError
	}
}

// mapErrorStatus maps an error to its HTTP status, domain kind and public
// message. A bare ent.NotFound has no domain kind, so PublicMessage would
// expose the generic internal text; it uses the canonical NotFound message
// instead. Domain-classified NotFound errors keep their own custom message.
func mapErrorStatus(err error) (int, domain.Kind, string) {
	kind := domain.KindOf(err)
	if kind != domain.KindUnexpected {
		return httpStatusForKind(kind), kind, domain.PublicMessage(err)
	}
	if ent.IsNotFound(err) {
		return http.StatusNotFound, domain.KindNotFound, "资源不存在"
	}
	return http.StatusInternalServerError, domain.KindUnexpected, domain.PublicMessage(err)
}

func errorMiddleware(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if len(c.Errors) == 0 || c.Writer.Written() {
			return
		}

		err := c.Errors.Last().Err
		clientCanceled := errors.Is(c.Request.Context().Err(), context.Canceled) &&
			(errors.Is(err, context.Canceled) || domain.IsKind(err, domain.KindCanceled))
		if clientCanceled {
			c.AbortWithStatus(statusClientClosedRequest)
			logger.DebugContext(c.Request.Context(), "request canceled",
				"method", c.Request.Method,
				"path", c.Request.URL.Path,
				"id", sloggin.GetRequestID(c),
			)
			return
		}

		status, _, message := mapErrorStatus(err)

		body := gin.H{"error": message}
		var coded codedError
		switch {
		case errors.Is(err, pan.ErrUnauthorized):
			body["code"] = "PAN_UNAUTHORIZED"
		case errors.Is(err, drive.ErrMediaDirectoryRequired):
			body["code"] = "PAN_DIRECTORY_REQUIRED"
		case errors.Is(err, drive.ErrSourceChanged):
			body["code"] = "PAN_SOURCE_CHANGED"
		case errors.Is(err, javdb.ErrLoginRequired):
			body["code"] = "JAVDB_LOGIN_REQUIRED"
		case errors.Is(err, javdb.ErrCaptchaRequired):
			body["code"] = "JAVDB_CAPTCHA_REQUIRED"
		case errors.As(err, &coded):
			body["code"] = coded.Code()
		}
		c.AbortWithStatusJSON(status, body)
	}
}

func recoveryMiddleware(logger *slog.Logger) gin.HandlerFunc {
	// Suppress Gin's raw panic/request dump; emit one sanitized diagnostic instead.
	return gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, recovered any) {
		logger.ErrorContext(c.Request.Context(), "request panicked",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"id", sloggin.GetRequestID(c),
			"error", redactLogURLs(fmt.Sprint(recovered)),
			"stack", string(debug.Stack()),
		)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "内部服务错误"})
	})
}
