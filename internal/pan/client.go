package pan

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/time/rate"
)

const (
	passportURL = "https://passportapi.115.com"
	qrcodeURL   = "https://qrcodeapi.115.com"
	apiURL      = "https://proapi.115.com"
)

type Client struct {
	http  *resty.Client
	media *http.Client
}

const (
	// requestTimeout bounds network I/O after throttling; media transfers only bound the
	// wait for response headers because video bodies stream for hours.
	requestTimeout = 35 * time.Second
	// requestGap keeps the client under the conservative 2 req/s observed for
	// 115 accounts; background scans must not consume the playback budget.
	requestGap = 500 * time.Millisecond
	// minuteLimit and hourLimit are rolling-window caps; they smooth bursts that
	// a QPS limiter alone would allow over a whole minute or hour.
	minuteLimit = 120
	hourLimit   = 7200
	// maxInFlight bounds concurrent in-flight requests to avoid tripping 115 risk control.
	maxInFlight = 2
	// maxInlineRetryWait caps waiting inside one request. A longer Retry-After
	// ends the request with an HTTPError hint so the task scheduler defers the
	// work instead of holding a worker.
	maxInlineRetryWait = 5 * time.Second
)

// New creates a 115 client. 115 is always reached directly: routing it through
// the upstream proxy is slower and trips risk control.
func New() *Client {
	// The transport starts the I/O timeout after shared throttling; a Client
	// timeout here would also count Retry-After waits against the I/O budget.
	httpClient := netx.NewRestyClient(nil, netx.RestyOptions{}).SetPreRequestHook(preserveEmptyUserAgent)
	httpClient.SetTransport(netx.NewThrottleTransport(netx.ThrottleOptions{
		Base:         httpClient.GetClient().Transport,
		Limiter:      rate.NewLimiter(rate.Every(requestGap), 1),
		MinuteLimit:  minuteLimit,
		HourLimit:    hourLimit,
		MaxInFlight:  maxInFlight,
		Timeout:      requestTimeout,
		Retries:      2,
		RetryWait:    time.Second,
		MaxRetryWait: maxInlineRetryWait,
	}))

	mediaTransport := netx.NewTransport(nil)
	mediaTransport.ResponseHeaderTimeout = requestTimeout
	return &Client{
		http:  httpClient,
		media: &http.Client{Transport: mediaTransport},
	}
}

func (client *Client) Close() {
	client.http.GetClient().CloseIdleConnections()
	client.media.CloseIdleConnections()
}

func (client *Client) request(request *resty.Request, method, endpoint string) (*resty.Response, error) {
	response, err := request.Execute(method, endpoint)
	if err != nil {
		return nil, err
	}
	if response.StatusCode() == http.StatusUnauthorized {
		return nil, ErrUnauthorized
	}
	if response.StatusCode() == http.StatusTooManyRequests {
		retryAfter := domain.ParseRetryAfter(response.Header().Get("Retry-After"), time.Now())
		if retryAfter <= 0 {
			retryAfter = RateLimitCooldown
		}
		return nil, &domain.HTTPError{Source: "115", StatusCode: response.StatusCode(), RetryAfter: retryAfter}
	}
	if !response.IsSuccess() {
		return nil, &domain.HTTPError{Source: "115", StatusCode: response.StatusCode(), RetryAfter: domain.ParseRetryAfter(response.Header().Get("Retry-After"), time.Now())}
	}
	return response, nil
}

// Passport and QR polling use a numeric state; the file API uses a boolean.
type authResponse[T any] struct {
	State   int    `json:"state"`
	Code    int    `json:"code"`
	Message string `json:"message"`
	Error   string `json:"error"`
	Errno   int    `json:"errno"`
	Data    T      `json:"data"`
}

func authRequest[T any](client *Client, request *resty.Request, method, endpoint string) (T, error) {
	var result authResponse[T]
	response, err := client.request(request, method, endpoint)
	if err != nil {
		return result.Data, err
	}
	if err := json.Unmarshal(response.Body(), &result); err != nil {
		return result.Data, fmt.Errorf("decode 115 authorization response: %w", err)
	}
	if result.Error != "" {
		return result.Data, &apiError{Code: result.Errno, Message: result.Error}
	}
	if result.State != 1 || result.Code != 0 {
		return result.Data, &apiError{Code: result.Code, Message: result.Message}
	}
	return result.Data, nil
}

type apiResponse struct {
	State   bool   `json:"state"`
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (response apiResponse) err() error {
	if !response.State || response.Code != 0 {
		if IsRateLimitMessage(response.Message) {
			return NewRateLimitError(response.Message)
		}
		return &apiError{Code: response.Code, Message: response.Message}
	}
	return nil
}

type apiPayload interface {
	err() error
}

func apiRequest[T apiPayload](client *Client, request *resty.Request, method, endpoint, action string) (T, error) {
	var result T
	response, err := client.request(request, method, endpoint)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(response.Body(), &result); err != nil {
		return result, fmt.Errorf("decode 115 %s: %w", action, err)
	}
	return result, result.err()
}

// Resty fills empty UA headers; this private marker preserves an explicit empty UA.
const emptyUserAgentSentinel = "__EMPTY__"

// Clear the marker after Resty builds the request, before handing it to the transport.
func preserveEmptyUserAgent(_ *resty.Client, req *http.Request) error {
	if req.Header.Get("User-Agent") == emptyUserAgentSentinel {
		req.Header.Set("User-Agent", "")
	}
	return nil
}
