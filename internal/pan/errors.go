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
	ErrUnauthorized         = domain.E(domain.KindUnauthorized, "pan authorization required", nil)
	ErrNotFound             = domain.E(domain.KindNotFound, "115 file not found", nil)
	ErrOfflineExists        = domain.E(domain.KindConflict, "115 offline task already exists", nil)
	ErrTranscodeUnavailable = errors.New("transcoded playback sources unavailable")
	ErrDownloadUnavailable  = errors.New("direct download URL unavailable")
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
