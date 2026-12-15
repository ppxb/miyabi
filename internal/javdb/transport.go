package javdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	http "github.com/bogdanfinn/fhttp"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
)

type transport struct {
	host       string
	client     netx.FingerprintHTTPClient
	deviceUUID string

	deviceMu      sync.Mutex
	device        DeviceCredentials
	persistDevice func(DeviceCredentials)
}

func newTransport(host string, client netx.FingerprintHTTPClient, options Options) (*transport, error) {
	host = strings.TrimRight(strings.TrimSpace(host), "/")
	if host == "" {
		return nil, errors.New("JavDB host is required")
	}
	return &transport{host: host, client: client, deviceUUID: options.DeviceUUID, device: options.Device}, nil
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

func (e *networkError) PublicMessage() string {
	return "JavDB 请求失败，请稍后重试"
}

func (t *transport) closeIdleConnections() {
	t.client.CloseIdleConnections()
}

func (t *transport) setDevice(device DeviceCredentials) {
	t.deviceMu.Lock()
	defer t.deviceMu.Unlock()
	t.device = device
}

func (t *transport) setDevicePersister(persist func(DeviceCredentials)) {
	t.deviceMu.Lock()
	defer t.deviceMu.Unlock()
	t.persistDevice = persist
}

const maxResponseBodyBytes = 4 << 20 // 4 MiB

func (t *transport) getJSON(
	ctx context.Context,
	path string,
	params url.Values,
	destination any,
) error {
	device, err := t.ensureDevice(ctx)
	if err != nil {
		return err
	}
	query := publicParams(t.deviceUUID)
	for key, values := range params {
		for _, value := range values {
			query.Add(key, value)
		}
	}
	request, err := t.newRequest(ctx, http.MethodGet, path, query.Encode(), nil, device)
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
	return readJSONResponse(response, destination)
}

func (t *transport) postForm(
	ctx context.Context,
	path string,
	form url.Values,
	destination any,
) error {
	device, err := t.ensureDevice(ctx)
	if err != nil {
		return err
	}
	var body []byte
	if form != nil {
		body = []byte(form.Encode())
	}
	request, err := t.newRequest(ctx, http.MethodPost, path, publicParams(t.deviceUUID).Encode(), body, device)
	if err != nil {
		return err
	}
	request.Header.Set("content-type", "application/x-www-form-urlencoded")
	response, err := t.client.Do(request)
	if err != nil {
		return &networkError{err: err}
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.CopyN(io.Discard, response.Body, 4096)
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
			return domain.E(domain.KindUnauthorized, "JavDB 登录失败，请检查用户名和密码", nil)
		}
		return &HTTPError{StatusCode: response.StatusCode, RetryAfter: domain.ParseRetryAfter(response.Header.Get("Retry-After"), time.Now())}
	}
	return readJSONResponse(response, destination)
}

func readJSONResponse(response *http.Response, destination any) error {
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

type deviceRegistrationBody struct {
	Platform         string `json:"platform"`
	AppVersion       string `json:"app_version"`
	AppVersionNumber string `json:"app_version_number"`
}

func (t *transport) ensureDevice(ctx context.Context) (DeviceCredentials, error) {
	t.deviceMu.Lock()
	if t.device.DeviceID != "" && t.device.DeviceSecret != "" {
		device := t.device
		t.deviceMu.Unlock()
		return device, nil
	}
	device, err := t.registerDevice(ctx)
	if err != nil {
		t.deviceMu.Unlock()
		return DeviceCredentials{}, err
	}
	t.device = device
	persist := t.persistDevice
	t.deviceMu.Unlock()
	if persist != nil {
		persist(device)
	}
	return device, nil
}

func (t *transport) registerDevice(ctx context.Context) (DeviceCredentials, error) {
	body, err := json.Marshal(deviceRegistrationBody{
		Platform:         "android",
		AppVersion:       appVersion,
		AppVersionNumber: appVersionNumber,
	})
	if err != nil {
		return DeviceCredentials{}, fmt.Errorf("encode JavDB device registration: %w", err)
	}
	request, err := t.signedRequest(ctx, http.MethodPost, deviceRegistrationPath, "", body, []byte(appSigningKey), appKeyID, "X-JD-Key")
	if err != nil {
		return DeviceCredentials{}, err
	}
	request.Header.Set("content-type", "application/json")
	response, err := t.client.Do(request)
	if err != nil {
		return DeviceCredentials{}, &networkError{err: err}
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.CopyN(io.Discard, response.Body, 4096)
		return DeviceCredentials{}, &HTTPError{StatusCode: response.StatusCode, RetryAfter: domain.ParseRetryAfter(response.Header.Get("Retry-After"), time.Now())}
	}
	var device DeviceCredentials
	if err := readJSONResponse(response, &device); err != nil {
		return DeviceCredentials{}, err
	}
	if device.DeviceID == "" || device.DeviceSecret == "" {
		return DeviceCredentials{}, errors.New("JavDB device registration response missing device_id/device_secret")
	}
	return device, nil
}

func (t *transport) newRequest(
	ctx context.Context,
	method string,
	path string,
	query string,
	body []byte,
	credentials DeviceCredentials,
) (*http.Request, error) {
	return t.signedRequest(ctx, method, path, query, body, []byte(credentials.DeviceSecret), credentials.DeviceID, "X-JD-Device")
}

func (t *transport) signedRequest(
	ctx context.Context,
	method string,
	path string,
	query string,
	body []byte,
	signingKey []byte,
	signerID string,
	signerHeader string,
) (*http.Request, error) {
	timestamp := time.Now().Unix()
	nonce, err := newNonce()
	if err != nil {
		return nil, fmt.Errorf("create JavDB nonce: %w", err)
	}
	path = "/" + strings.TrimLeft(path, "/")
	canonical := jd2Canonical(method, path, query, body, timestamp, nonce, signerID)
	endpoint := t.host + path
	if query != "" {
		endpoint += "?" + query
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, fmt.Errorf("create JavDB request: %w", err)
	}
	request.Header.Set("accept-language", defaultLanguage)
	request.Header.Set("connection", "keep-alive")
	request.Header.Set(signerHeader, signerID)
	request.Header.Set("X-JD-Ts", fmt.Sprintf("%d", timestamp))
	request.Header.Set("X-JD-Nonce", nonce)
	request.Header.Set("X-JD-Sign", jd2Sign(signingKey, canonical))
	request.Header.Set("user-agent", userAgent)
	if signerHeader == "X-JD-Device" {
		if token, _ := ctx.Value(authTokenKey{}).(string); token != "" {
			request.Header.Set("authorization", "Bearer "+token)
		}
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
