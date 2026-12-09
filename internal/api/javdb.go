package api

import (
	"context"
	"errors"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/javdb"
)

// JavDBManager defines the contract for reading and saving the optional JavDB
// account used for category browsing.
type JavDBManager interface {
	JavDBConfig(context.Context) (javdb.Config, error)
	JavDBStatus(context.Context) (javdb.Status, error)
	UpdateJavDBConfig(context.Context, javdb.Config) error
	JavDBCaptcha(context.Context) (javdb.Captcha, error)
	LoginJavDB(context.Context, javdb.LoginRequest) (javdb.Status, error)
}

func javdbConfigHandler(manager JavDBManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg, err := manager.JavDBConfig(c.Request.Context())
		respond(c, cfg, err)
	}
}

func javdbStatusHandler(manager JavDBManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		status, err := manager.JavDBStatus(c.Request.Context())
		respond(c, status, err)
	}
}

func javdbUpdateHandler(manager JavDBManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg, ok := bindJSON[javdb.Config](c)
		if !ok {
			return
		}
		if err := manager.UpdateJavDBConfig(c.Request.Context(), cfg); err != nil {
			c.Error(err)
			return
		}
		updated, err := manager.JavDBConfig(c.Request.Context())
		respond(c, updated, err)
	}
}

func javdbCaptchaHandler(manager JavDBManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		captcha, err := manager.JavDBCaptcha(c.Request.Context())
		respond(c, captcha, err)
	}
}

func javdbLoginHandler(manager JavDBManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		req, ok := bindJSON[javdb.LoginRequest](c)
		if !ok {
			return
		}
		if req.Username == "" || req.Password == "" || req.CaptchaKey == "" || req.Captcha == "" {
			c.Error(badRequest(errors.New("JavDB 登录需要用户名、密码和验证码")))
			return
		}
		status, err := manager.LoginJavDB(c.Request.Context(), req)
		respond(c, status, err)
	}
}
