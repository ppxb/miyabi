package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/pan"
)

type pikPakLoginStub struct {
	DriveManager
}

func (pikPakLoginStub) BeginPikPakLogin(context.Context) (drive.PikPakLoginSession, error) {
	return drive.PikPakLoginSession{
		ID:        uuid.NewString(),
		QRCodeURL: "https://mypikpak.com/drive/qr-login?user_code=user",
	}, nil
}

func (pikPakLoginStub) PikPakLoginStatus(context.Context, string) (drive.LoginStatus, error) {
	return drive.LoginStatus{State: pan.LoginAuthorized, AccountID: "account-1"}, nil
}

func pikPakLoginRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := gin.New()
	router.Use(errorMiddleware(logger))
	router.POST("/pikpak/login", panBeginPikPakLoginHandler(pikPakLoginStub{}))
	router.GET("/pikpak/login/:id", panPikPakLoginStatusHandler(pikPakLoginStub{}))
	return router
}

func TestPikPakLoginHandlersStartAndPoll(t *testing.T) {
	router := pikPakLoginRouter()
	begin := postJSON(router, "/pikpak/login", `{}`)
	if begin.Code != http.StatusOK {
		t.Fatalf("begin status = %d, body = %s", begin.Code, begin.Body.String())
	}
	var session drive.PikPakLoginSession
	if err := json.Unmarshal(begin.Body.Bytes(), &session); err != nil ||
		session.ID == "" || session.QRCodeURL == "" {
		t.Fatalf("begin body = %s, err = %v", begin.Body.String(), err)
	}

	status := getRequest(router, "/pikpak/login/"+session.ID)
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
}
