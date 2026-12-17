package javdb

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/time/rate"
)

type fixtureCall struct {
	path   string
	params url.Values
}

type fixtureTransport struct {
	responses map[string][]byte
	calls     []fixtureCall
}

func (transport *fixtureTransport) getJSON(
	_ context.Context,
	path string,
	params url.Values,
	destination any,
) error {
	transport.calls = append(transport.calls, fixtureCall{path: path, params: params})
	body, ok := transport.responses[path]
	if !ok {
		return fmt.Errorf("missing fixture for %s", path)
	}
	return decodeEnvelope(body, destination)
}

func (*fixtureTransport) closeIdleConnections() {}

func fixtureFile(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func clientWithTransport(transport jsonTransport) *Client {
	return &Client{
		gate:      netx.NewRequestGate(rate.NewLimiter(rate.Inf, 1)),
		transport: transport,
	}
}

func fingerprintFetchClient(fingerprint netx.FingerprintHTTPClient) *netx.Client {
	return netx.NewFingerprintWithHTTP(fingerprint, netx.Config{
		Source:        "javdb",
		MaxBody:       maxResponseBodyBytes,
		Status:        apiStatus,
		RetryCooldown: true,
	})
}

var _ = domain.Media{}
