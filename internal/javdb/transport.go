package javdb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
)

type transport struct {
	host       string
	client     netx.FingerprintHTTPClient
	deviceUUID string
}

func newTransport(host string, client netx.FingerprintHTTPClient, options Options) (*transport, error) {
	host = strings.TrimRight(strings.TrimSpace(host), "/")
	if host == "" {
		return nil, errors.New("JavDB host is required")
	}
	return &transport{host: host, client: client, deviceUUID: options.DeviceUUID}, nil
}

type networkError struct {
	err error
}

func (e *networkError) Error() string {
	return e.err.Error()
}

func (e *networkError) Unwrap() error {
	return e.err
}

func (e *networkError) DomainKind() domain.Kind { return domain.KindUpstream }

func (t *transport) closeIdleConnections() {
	t.client.CloseIdleConnections()
}

const maxResponseBodyBytes = 4 << 20 // 4 MiB

func (t *transport) getJSON(
	ctx context.Context,
	path string,
	params url.Values,
	destination any,
) error {
	request, err := t.newRequest(ctx, path, params, time.Now().Unix())
	if err != nil {
		return err
	}
	response, err := t.client.Do(request)
	if err != nil {
		return &networkError{err: err}
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.CopyN(io.Discard, response.Body, 4096)
		return &HTTPError{StatusCode: response.StatusCode, RetryAfter: domain.ParseRetryAfter(response.Header.Get("Retry-After"), time.Now())}
	}

	limited := io.LimitReader(response.Body, maxResponseBodyBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return &networkError{err: fmt.Errorf("read JavDB response: %w", err)}
	}
	if int64(len(body)) > maxResponseBodyBytes {
		return &networkError{err: fmt.Errorf("JavDB response exceeded %d bytes limit", maxResponseBodyBytes)}
	}
	return decodeEnvelope(body, destination)
}

func (t *transport) newRequest(
	ctx context.Context,
	path string,
	params url.Values,
	timestamp int64,
) (*http.Request, error) {
	query := publicParams(t.deviceUUID)
	for key, values := range params {
		for _, value := range values {
			query.Add(key, value)
		}
	}

	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		t.host+"/"+strings.TrimLeft(path, "/")+"?"+query.Encode(),
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("create JavDB request: %w", err)
	}
	request.Header.Set("accept-language", defaultLanguage)
	request.Header.Set("connection", "keep-alive")
	request.Header.Set("jdsignature", signature(timestamp))
	request.Header.Set("user-agent", userAgent)
	if token, _ := ctx.Value(authTokenKey{}).(string); token != "" {
		request.Header.Set("authorization", "Bearer "+token)
	}
	return request, nil
}

// publicParams are the device and app identifiers every App API request carries.
func publicParams(deviceUUID string) url.Values {
	return url.Values{
		"app_channel":        {"official"},
		"app_version":        {appVersion},
		"app_version_number": {appVersionNumber},
		"platform":           {"android"},
		"system_version":     {"13"},
		"device_model":       {"Pixel 6"},
		"device_name":        {"Pixel"},
		"device_uuid":        {deviceUUID},
	}
}
