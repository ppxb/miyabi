package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

type serverSettingsStub struct {
	publicURL string
	err       error
}

func (stub *serverSettingsStub) PublicURL() string { return stub.publicURL }

func (stub *serverSettingsStub) UpdatePublicURL(_ context.Context, raw string) (string, error) {
	if stub.err != nil {
		return "", stub.err
	}
	stub.publicURL = raw
	return raw, nil
}

func TestServerSettingsEndpoints(t *testing.T) {
	stub := &serverSettingsStub{publicURL: "http://192.168.1.50:8080"}
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		Server: stub,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/settings/server", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", rec.Code, rec.Body)
	}
	var got serverSettingsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.PublicURL != "http://192.168.1.50:8080" {
		t.Fatalf("GET = %+v, err = %v", got, err)
	}

	rec = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/api/settings/server",
		bytes.NewReader([]byte(`{"public_url":"https://miyabi.example.com"}`)))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, request)
	if rec.Code != http.StatusOK || stub.publicURL != "https://miyabi.example.com" {
		t.Fatalf("PUT status = %d, body = %s, updated = %q", rec.Code, rec.Body, stub.publicURL)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.PublicURL != "https://miyabi.example.com" {
		t.Fatalf("PUT = %+v, err = %v", got, err)
	}
}
