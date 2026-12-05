package pikpak

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewWithBases(server.URL, server.URL)
}

func TestPollDeviceLoginMapsStates(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantState pan.LoginState
	}{
		{"pending", http.StatusBadRequest, `{"error":"authorization_pending","error_code":4050}`, pan.LoginWaiting},
		{"slow down", http.StatusBadRequest, `{"error":"slow_down"}`, pan.LoginWaiting},
		{"scanned", http.StatusBadRequest, `{"error":"waiting_consent"}`, pan.LoginScanned},
		{"denied", http.StatusBadRequest, `{"error":"access_denied"}`, pan.LoginCanceled},
		{"expired", http.StatusBadRequest, `{"error":"expired_token"}`, pan.LoginExpired},
		{"invalid grant", http.StatusBadRequest, `{"error":"invalid_grant"}`, pan.LoginExpired},
		{"authorized", http.StatusOK, `{"access_token":"access","refresh_token":"refresh","expires_in":7200}`, pan.LoginAuthorized},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/auth/token" {
					t.Errorf("path = %s", r.URL.Path)
				}
				w.WriteHeader(testCase.status)
				fmt.Fprint(w, testCase.body)
			})
			_, state, err := client.PollDeviceLogin(context.Background(), "device")
			if err != nil {
				t.Fatal(err)
			}
			if state != testCase.wantState {
				t.Fatalf("state = %q, want %q", state, testCase.wantState)
			}
		})
	}
}

func TestRefreshTokenPreservesRefreshTokenWhenOmitted(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/token" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"access_token":"new-access","expires_in":7200}`)
	})
	tokens, err := client.RefreshToken(context.Background(), "old-refresh")
	if err != nil {
		t.Fatal(err)
	}
	if tokens.AccessToken != "new-access" || tokens.RefreshToken != "old-refresh" {
		t.Fatalf("tokens = %+v", tokens)
	}
}

func TestRefreshTokenClassifiesErrors(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		body         string
		wantUnauth   bool
		wantUpstream bool
	}{
		{"invalid grant", http.StatusBadRequest, `{"error":"invalid_grant"}`, true, false},
		{"invalid request", http.StatusBadRequest, `{"error":"invalid_request"}`, false, true},
		{"server error", http.StatusInternalServerError, `internal error`, false, true},
		{"malformed success", http.StatusOK, `<html>proxy error</html>`, false, true},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(testCase.status)
				fmt.Fprint(w, testCase.body)
			})
			_, err := client.RefreshToken(context.Background(), "refresh")
			if err == nil {
				t.Fatal("expected error")
			}
			if errors.Is(err, pan.ErrUnauthorized) != testCase.wantUnauth {
				t.Fatalf("errors.Is(ErrUnauthorized) = %v, err = %v", errors.Is(err, pan.ErrUnauthorized), err)
			}
			if domain.IsKind(err, domain.KindUpstream) != testCase.wantUpstream {
				t.Fatalf("domain.IsKind(Upstream) = %v, err = %v", domain.IsKind(err, domain.KindUpstream), err)
			}
		})
	}
}
