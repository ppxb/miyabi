package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/javdb"
	"github.com/ppxb/miyabi/internal/pan"
	sloggin "github.com/samber/slog-gin"
)

// 499 distinguishes requests abandoned by the caller from server failures.
const statusClientClosedRequest = 499

var errCrossOrigin = domain.E(domain.KindInvalid, "不允许跨来源修改请求", nil)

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

func bindingError(err error) error {
	message := "请求参数无效"
	if failures, ok := errors.AsType[validator.ValidationErrors](err); ok && len(failures) > 0 {
		switch failures[0].Tag() {
		case "required":
			message = "缺少必填参数"
		case "min", "max", "gte", "lte", "gt", "lt", "len":
			message = "请求参数超出允许范围"
		case "oneof":
			message = "请求参数值不合法"
		}
	} else if _, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		message = "请求参数类型不正确"
	} else if _, ok := errors.AsType[*strconv.NumError](err); ok {
		message = "请求参数类型不正确"
	} else if _, ok := errors.AsType[*json.SyntaxError](err); ok || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		message = "请求数据格式不正确"
	}
	return domain.E(domain.KindInvalid, message, err)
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
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return http.StatusRequestEntityTooLarge, domain.KindInvalid, "请求数据过大"
	}
	if errors.Is(err, errCrossOrigin) {
		return http.StatusForbidden, domain.KindInvalid, errCrossOrigin.PublicMessage()
	}
	kind := domain.KindOf(err)
	if kind != domain.KindUnexpected {
		return httpStatusForKind(kind), kind, domain.PublicMessage(err)
	}
	if ent.IsNotFound(err) {
		return http.StatusNotFound, domain.KindNotFound, "资源不存在"
	}
	return http.StatusInternalServerError, domain.KindUnexpected, domain.PublicMessage(err)
}

func errorCode(err error) string {
	switch {
	case errors.Is(err, errCrossOrigin):
		return "CROSS_ORIGIN_DENIED"
	case errors.Is(err, pan.ErrUnauthorized):
		return "PAN_UNAUTHORIZED"
	case errors.Is(err, drive.ErrMediaDirectoryRequired):
		return "PAN_DIRECTORY_REQUIRED"
	case errors.Is(err, drive.ErrSourceChanged):
		return "PAN_SOURCE_CHANGED"
	case errors.Is(err, javdb.ErrLoginRequired):
		return "JAVDB_LOGIN_REQUIRED"
	case errors.Is(err, javdb.ErrCaptchaRequired):
		return "JAVDB_CAPTCHA_REQUIRED"
	}
	if coded, ok := errors.AsType[codedError](err); ok {
		return coded.Code()
	}
	return ""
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
		if code := errorCode(err); code != "" {
			body["code"] = code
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
