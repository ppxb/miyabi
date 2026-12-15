package pan

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestOfflineRejectionRequiresDefiniteResponse(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&apiError{Code: 12345, Message: "空间不足"}, true},
		{&apiError{Code: 10008}, false},
		{&apiError{Code: 99}, false},
		{&apiError{Code: 12345, Message: "访问上限"}, false},
		{&apiError{}, false},
		{&domain.HTTPError{StatusCode: 404}, true},
		{&domain.HTTPError{StatusCode: 503}, false},
		{domain.E(domain.KindUpstream, "响应缺少任务信息", nil), false},
	} {
		if got := IsOfflineRejection(tc.err); got != tc.want {
			t.Errorf("IsOfflineRejection(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestAPIErrorExposesPublicMessageWithoutLosingDiagnostics(t *testing.T) {
	want := "本视频正在云端转码中，请耐心等待"
	err := fmt.Errorf("get 115 playback URL: %w", &apiError{Code: 409, Message: want})
	var public interface{ PublicMessage() string }
	if !errors.As(err, &public) || public.PublicMessage() != want {
		t.Fatalf("public message = %#v, error = %v", public, err)
	}
	if !strings.Contains(err.Error(), "get 115 playback URL: 115 error 409:") {
		t.Fatalf("diagnostic context was lost: %v", err)
	}
	unauthorized := fmt.Errorf("read account: %w", &apiError{Code: 40140115, Message: "授权已过期"})
	if !errors.Is(unauthorized, ErrUnauthorized) || !errors.As(unauthorized, &public) || public.PublicMessage() != "授权已过期" {
		t.Fatal("public messages changed authorization error handling")
	}
}

func TestAPIRateLimitErrorRequestsCooldown(t *testing.T) {
	err := &apiError{Message: "已达到当前访问上限，请稍后再试"}
	wait, retry := domain.RetryDelay(err)
	if !retry || wait != time.Hour {
		t.Fatalf("RetryDelay = %v, %v; want %v, true", wait, retry, time.Hour)
	}
}

func TestNewRateLimitErrorIsSharedAcrossProviders(t *testing.T) {
	err := NewRateLimitError("请求过于频繁，请稍后再试")
	wait, retry := domain.RetryDelay(err)
	if !retry || wait != RateLimitCooldown {
		t.Fatalf("RetryDelay = %v, %v; want %v, true", wait, retry, RateLimitCooldown)
	}
	if !domain.IsKind(err, domain.KindRateLimited) {
		t.Fatalf("kind = %v, want rate limited", domain.KindOf(err))
	}
}

func TestAPINormalErrorDoesNotRetry(t *testing.T) {
	err := errors.New("ordinary upstream failure")
	_, retry := domain.RetryDelay(err)
	if retry {
		t.Fatal("ordinary error should not be retryable")
	}
}

func TestPublicErrorMessagesAreChinese(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"unauthorized", ErrUnauthorized, "网盘登录已失效，请前往设置重新登录"},
		{"not found", ErrNotFound, "网盘文件不存在"},
		{"offline exists", ErrOfflineExists, "网盘离线任务已存在"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := domain.PublicMessage(tc.err); got != tc.want {
				t.Fatalf("public message = %q, want %q", got, tc.want)
			}
		})
	}
}
