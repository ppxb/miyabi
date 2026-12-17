package javdb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	httpclient "github.com/bogdanfinn/fhttp"
	"github.com/ppxb/miyabi/internal/netx"
)

type responseClient struct {
	response *httpclient.Response
}

func (client *responseClient) Do(*httpclient.Request) (*httpclient.Response, error) {
	return client.response, nil
}

func (*responseClient) CloseIdleConnections() {}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

func (failingBody) Close() error {
	return nil
}

func TestTransportBuildsSignedAppRequest(t *testing.T) {
	tr := &transport{
		host:       "https://api.example",
		deviceUUID: "device-1",
		device:     DeviceCredentials{DeviceID: "device-1", DeviceSecret: "device-secret-1"},
	}
	credentials := tr.device
	request, err := tr.newRequest(
		context.Background(),
		httpclient.MethodGet,
		"/api/v2/search",
		"device_uuid=device-1&q=SSIS-589",
		nil,
		credentials,
	)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(request.URL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("q") != "SSIS-589" || query.Get("device_uuid") != "device-1" {
		t.Fatalf("query = %v", query)
	}
	if got := request.Header.Get("accept-language"); got != defaultLanguage {
		t.Fatalf("accept-language = %q, want %q", got, defaultLanguage)
	}
	if got := request.Header.Get("X-JD-Device"); got != credentials.DeviceID {
		t.Fatalf("X-JD-Device = %q, want %q", got, credentials.DeviceID)
	}
	ts, err := parseInt64(request.Header.Get("X-JD-Ts"))
	if err != nil {
		t.Fatalf("X-JD-Ts = %q: %v", request.Header.Get("X-JD-Ts"), err)
	}
	nonce := request.Header.Get("X-JD-Nonce")
	if len(nonce) != appNonceLength {
		t.Fatalf("X-JD-Nonce length = %d, want %d", len(nonce), appNonceLength)
	}
	canonical := jd2Canonical(httpclient.MethodGet, "/api/v2/search", parsed.RawQuery, nil, ts, nonce, credentials.DeviceID)
	if got, want := request.Header.Get("X-JD-Sign"), jd2Sign([]byte(credentials.DeviceSecret), canonical); got != want {
		t.Fatalf("X-JD-Sign = %q, want %q", got, want)
	}
	if got := request.Header.Get("user-agent"); got != userAgent {
		t.Fatalf("user-agent = %q", got)
	}
	if got := request.Header.Get("jdsignature"); got != "" {
		t.Fatalf("legacy jdsignature = %q, want empty", got)
	}
}

func parseInt64(value string) (int64, error) {
	var result int64
	for _, char := range value {
		if char < '0' || char > '9' {
			return 0, errors.New("non-digit")
		}
		result = result*10 + int64(char-'0')
	}
	return result, nil
}

func TestTransportRegistersDeviceAndSignsRequests(t *testing.T) {
	const (
		deviceID     = "device-abc"
		deviceSecret = "device-secret-xyz"
	)
	var mu sync.Mutex
	var handlerErr error
	setErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if handlerErr == nil {
			handlerErr = err
		}
		mu.Unlock()
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case deviceRegistrationPath:
			if r.Method != http.MethodPost {
				setErr(errors.New("registration method = " + r.Method))
			}
			if got := r.Header.Get("X-JD-Key"); got != appKeyID {
				setErr(errors.New("X-JD-Key = " + got))
			}
			if got := r.Header.Get("X-JD-Device"); got != "" {
				setErr(errors.New("registration carried X-JD-Device"))
			}
			ts, err := parseInt64(r.Header.Get("X-JD-Ts"))
			if err != nil {
				setErr(errors.New("registration X-JD-Ts invalid"))
			}
			canonical := jd2Canonical(r.Method, r.URL.Path, r.URL.RawQuery, body, ts, r.Header.Get("X-JD-Nonce"), appKeyID)
			if got, want := r.Header.Get("X-JD-Sign"), jd2Sign([]byte(appSigningKey), canonical); got != want {
				setErr(errors.New("registration signature mismatch"))
			}
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"success":1,"data":{"device_id":"device-abc","device_secret":"device-secret-xyz","server_time":1784134914}}`))
		case "/api/v1/movies/tags":
			if got := r.Header.Get("X-JD-Device"); got != deviceID {
				setErr(errors.New("X-JD-Device = " + got))
			}
			ts, err := parseInt64(r.Header.Get("X-JD-Ts"))
			if err != nil {
				setErr(errors.New("request X-JD-Ts invalid"))
			}
			canonical := jd2Canonical(r.Method, r.URL.Path, r.URL.RawQuery, body, ts, r.Header.Get("X-JD-Nonce"), deviceID)
			if got, want := r.Header.Get("X-JD-Sign"), jd2Sign([]byte(deviceSecret), canonical); got != want {
				setErr(errors.New("request signature mismatch"))
			}
			if got := r.URL.Query().Get("page"); got != "1" {
				setErr(errors.New("page = " + got))
			}
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"success":1,"data":{"movies":[]}}`))
		default:
			setErr(errors.New("unexpected path " + r.URL.Path))
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	fingerprint, err := netx.NewProxiedFingerprintClient(nil, netx.FingerprintOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer fingerprint.Close()
	tr := &transport{host: server.URL, client: fingerprintFetchClient(fingerprint), deviceUUID: "00000000-0000-4000-8000-000000000000"}
	var persisted DeviceCredentials
	tr.setDevicePersister(func(device DeviceCredentials) { persisted = device })

	var destination wireMoviesData
	if err := tr.getJSON(context.Background(), "/api/v1/movies/tags", url.Values{"page": {"1"}}, &destination); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotErr := handlerErr
	mu.Unlock()
	if gotErr != nil {
		t.Fatal(gotErr)
	}
	if persisted.DeviceID != deviceID || persisted.DeviceSecret != deviceSecret {
		t.Fatalf("persisted device = %#v", persisted)
	}
}

func TestTransportClassifiesResponseReadFailureAsNetworkError(t *testing.T) {
	tr := &transport{
		host:       "https://api.example",
		deviceUUID: "device-1",
		device:     DeviceCredentials{DeviceID: "device-1", DeviceSecret: "device-secret-1"},
		client: fingerprintFetchClient(&responseClient{response: &httpclient.Response{
			StatusCode: 200,
			Body:       failingBody{},
		}}),
	}

	err := tr.getJSON(context.Background(), "/api/v2/search", nil, nil)
	var network *networkError
	if !errors.As(err, &network) || !strings.Contains(err.Error(), "read JavDB response") {
		t.Fatalf("error = %v, want networkError", err)
	}
}

type infiniteBody struct{}

func (infiniteBody) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

func (infiniteBody) Close() error {
	return nil
}

func TestTransportLimitsResponseBodyExceedingMax(t *testing.T) {
	tr := &transport{
		host:       "https://api.example",
		deviceUUID: "device-1",
		device:     DeviceCredentials{DeviceID: "device-1", DeviceSecret: "device-secret-1"},
		client: fingerprintFetchClient(&responseClient{response: &httpclient.Response{
			StatusCode: 200,
			Body:       infiniteBody{},
		}}),
	}

	err := tr.getJSON(context.Background(), "/api/v2/search", nil, nil)
	var network *networkError
	if !errors.As(err, &network) || !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("error = %v, want networkError with exceeded limit", err)
	}
}
