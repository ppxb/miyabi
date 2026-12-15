package pan

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

// RateLimitCooldown is the provider-wide cooldown after a risk-control or
// rate-limit response. It is shared by all pan providers so their tasks handle
// limits consistently.
const RateLimitCooldown = time.Hour

func IsRateLimitMessage(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(message, "访问上限") ||
		strings.Contains(message, "请求过于频繁") ||
		strings.Contains(message, "限流") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "too many request") ||
		strings.Contains(lower, "too frequent")
}

// NewRateLimitError marks a provider response as rate-limited and asks the
// task scheduler to retry it after the shared cooldown.
func NewRateLimitError(message string) error {
	if strings.TrimSpace(message) == "" {
		message = "请求过于频繁，请稍后再试"
	}
	return &domain.RetryError{Cause: domain.E(domain.KindRateLimited, message, nil), After: RateLimitCooldown}
}

var (
	ErrUnauthorized         = domain.E(domain.KindUnauthorized, "网盘登录已失效，请前往设置重新登录", nil)
	ErrNotFound             = domain.E(domain.KindNotFound, "网盘文件不存在", nil)
	ErrOfflineExists        = domain.E(domain.KindConflict, "网盘离线任务已存在", nil)
	ErrTranscodeUnavailable = errors.New("网盘暂不支持转码播放")
	ErrDownloadUnavailable  = errors.New("网盘暂不支持直接下载")
)

type apiError struct {
	Code    int
	Message string
}

func (err *apiError) Error() string {
	return fmt.Sprintf("115 error %d: %s", err.Code, err.Message)
}

func (err *apiError) PublicMessage() string {
	return err.Message
}

func (err *apiError) Retryable() bool {
	return IsRateLimitMessage(err.Message)
}

func (err *apiError) RetryWait() time.Duration {
	return RateLimitWait(err.Message)
}

// RateLimitWait returns the cooldown for provider messages reporting a limit.
func RateLimitWait(message string) time.Duration {
	if IsRateLimitMessage(message) {
		return RateLimitCooldown
	}
	return 0
}

func (err *apiError) DomainKind() domain.Kind { return APIErrorKind(err) }

// IsOfflineRejection applies only to AddOffline's response. A provider error
// with no business code may be an incomplete response, not a rejection.
func IsOfflineRejection(err error) bool {
	if errors.Is(err, ErrOfflineExists) || errors.Is(err, ErrUnauthorized) {
		return false
	}
	var api *apiError
	if errors.As(err, &api) {
		return api.Code != 0 && !api.Retryable()
	}
	var response *domain.Error
	if errors.As(err, &response) {
		return response.Kind == domain.KindInvalid || response.Kind == domain.KindConflict || response.Kind == domain.KindNotFound
	}
	var httpErr *domain.HTTPError
	return errors.As(err, &httpErr) && (httpErr.StatusCode == 400 || httpErr.StatusCode == 404 || httpErr.StatusCode == 422)
}

// APIErrorKind lets each provider map its own codes via errors.Is.
func APIErrorKind(err error) domain.Kind {
	switch {
	case errors.Is(err, ErrUnauthorized):
		return domain.KindUnauthorized
	case errors.Is(err, ErrNotFound):
		return domain.KindNotFound
	case errors.Is(err, ErrOfflineExists):
		return domain.KindConflict
	default:
		return domain.KindUpstream
	}
}

func (err *apiError) Is(target error) bool {
	if target == ErrNotFound {
		return err.Code == 430004
	}
	if target == ErrOfflineExists {
		return err.Code == 10008
	}
	if target != ErrUnauthorized {
		return false
	}
	switch err.Code {
	case 99, 40140114, 40140115, 40140116, 40140119, 40140120,
		40140123, 40140124, 40140125, 40140126:
		return true
	default:
		return false
	}
}
