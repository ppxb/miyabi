package netx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestPoliteClientDoReturnsBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("page"))
	}))
	defer server.Close()
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := PoliteClient{HTTP: server.Client(), MaxBody: 16}
	body, err := client.Do(context.Background(), request)
	if err != nil || string(body) != "page" {
		t.Fatalf("Do = %q, %v", body, err)
	}
}

func TestPoliteClientDoRejectsOversizedBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("too large"))
	}))
	defer server.Close()
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := PoliteClient{HTTP: server.Client(), MaxBody: 3}
	if _, err := client.Do(context.Background(), request); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("Do error = %v, want ErrBodyTooLarge", err)
	}
}

func TestPoliteClientDoDefaultStatusError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := PoliteClient{HTTP: server.Client(), MaxBody: 16, Source: "test"}
	_, err = client.Do(context.Background(), request)
	var response *domain.HTTPError
	if !errors.As(err, &response) || response.Source != "test" || response.StatusCode != http.StatusTooManyRequests || response.RetryAfter != 7*time.Second {
		t.Fatalf("Do error = %#v", err)
	}
}

func TestPoliteClientDoUsesStatusMapper(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("mapped")
	client := PoliteClient{HTTP: server.Client(), MaxBody: 16, Status: func(*http.Response) error { return sentinel }}
	if _, err := client.Do(context.Background(), request); !errors.Is(err, sentinel) {
		t.Fatalf("Do error = %v, want mapped sentinel", err)
	}
}
