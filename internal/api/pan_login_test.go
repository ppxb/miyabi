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

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/pan"
)

type loginStub struct {
	DriveManager
	provider string
}

func (stub *loginStub) BeginLogin(_ context.Context, provider string) (drive.LoginSession, error) {
	stub.provider = provider
	return drive.LoginSession{ID: uuid.NewString(), QRCodeURL: "fixture-qr:" + provider}, nil
}

func (stub *loginStub) LoginStatus(_ context.Context, provider, _ string) (drive.LoginStatus, error) {
	stub.provider = provider
	return drive.LoginStatus{State: pan.LoginAuthorized, AccountID: "account-1"}, nil
}

func panLoginRouter(stub *loginStub) *gin.Engine {
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := gin.New()
	router.Use(errorMiddleware(logger))
	router.POST("/:provider/login", panBeginLoginHandler(stub))
	router.GET("/:provider/login/:id", panLoginStatusHandler(stub))
	return router
}

func postJSON(router *gin.Engine, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	request.Header.Set("content-type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func getRequest(router *gin.Engine, path string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func TestLoginHandlersStartAndPollPerProvider(t *testing.T) {
	for _, provider := range []string{"115", "guangya", "pikpak"} {
		t.Run(provider, func(t *testing.T) {
			stub := &loginStub{}
			router := panLoginRouter(stub)
			begin := postJSON(router, "/"+provider+"/login", `{}`)
			if begin.Code != http.StatusOK {
				t.Fatalf("begin status = %d, body = %s", begin.Code, begin.Body.String())
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(begin.Body.Bytes(), &fields); err != nil {
				t.Fatal(err)
			}
			if _, ok := fields["qr_code_url"]; !ok {
				t.Fatalf("begin body missing qr_code_url: %s", begin.Body.String())
			}
			if _, ok := fields["qr_code"]; ok {
				t.Fatalf("begin body still has qr_code: %s", begin.Body.String())
			}
			var session drive.LoginSession
			if err := json.Unmarshal(begin.Body.Bytes(), &session); err != nil ||
				session.ID == "" || session.QRCodeURL != "fixture-qr:"+provider {
				t.Fatalf("begin body = %s, err = %v", begin.Body.String(), err)
			}
			if stub.provider != provider {
				t.Fatalf("begin provider = %q, want %q", stub.provider, provider)
			}

			status := getRequest(router, "/"+provider+"/login/"+session.ID)
			if status.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", status.Code, status.Body.String())
			}
			var login drive.LoginStatus
			if err := json.Unmarshal(status.Body.Bytes(), &login); err != nil {
				t.Fatal(err)
			}
			if login.State != pan.LoginAuthorized || login.AccountID != "account-1" {
				t.Fatalf("login = %+v", login)
			}
			if stub.provider != provider {
				t.Fatalf("status provider = %q, want %q", stub.provider, provider)
			}
		})
	}
}

func TestLoginHandlersRejectUnknownProvider(t *testing.T) {
	stub := &loginStub{}
	router := panLoginRouter(stub)
	begin := postJSON(router, "/unknown/login", `{}`)
	if begin.Code != http.StatusBadRequest {
		t.Fatalf("begin status = %d, body = %s", begin.Code, begin.Body.String())
	}
	status := getRequest(router, "/unknown/login/"+uuid.NewString())
	if status.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", status.Code, status.Body.String())
	}
	if stub.provider != "" {
		t.Fatalf("unknown provider reached drive: %q", stub.provider)
	}
}
