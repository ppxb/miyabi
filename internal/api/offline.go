package api

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/offline"
)

type OfflineManager interface {
	AcceptForAccount(context.Context, string, string, string, string) (domain.OfflineSubmission, error)
	AcceptLink(context.Context, string, string, string) (domain.OfflineSubmission, error)
	ActivityForAccount(context.Context, string) (offline.Activity, error)
	ActivityForCode(context.Context, string) (offline.Activity, error)
	Cancel(context.Context, int) (domain.OfflineSubmission, error)
	TryNext(context.Context, int) (domain.OfflineSubmission, error)
}

func offlineControlHandler(manager OfflineManager, next bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			ID int `uri:"id" binding:"required,min=1"`
		}](c)
		if !ok {
			return
		}
		var result domain.OfflineSubmission
		var err error
		if next {
			result, err = manager.TryNext(c.Request.Context(), uri.ID)
		} else {
			result, err = manager.Cancel(c.Request.Context(), uri.ID)
		}
		accepted(c, result, err)
	}
}

func offlineActivityHandler(manager OfflineManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[struct {
			Code      string `form:"code"`
			AccountID string `form:"account_id"`
		}](c)
		if !ok {
			return
		}
		var activity offline.Activity
		var err error
		if query.Code != "" {
			activity, err = manager.ActivityForCode(c.Request.Context(), query.Code)
		} else {
			activity, err = manager.ActivityForAccount(c.Request.Context(), query.AccountID)
		}
		respond(c, activity, err)
	}
}

type offlineInput struct {
	AccountID   string `json:"account_id" binding:"required"`
	DirectoryID string `json:"directory_id"`
	Hash        string `json:"hash" binding:"required,len=40,hexadecimal"`
}

func offlineAddHandler(offline OfflineManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[movieURI](c)
		if !ok {
			return
		}
		input, ok := bindJSON[offlineInput](c)
		if !ok {
			return
		}
		submission, err := offline.AcceptForAccount(c.Request.Context(), input.AccountID, input.DirectoryID, uri.ID, input.Hash)
		accepted(c, submission, err)
	}
}

type offlineLinkInput struct {
	AccountID   string `json:"account_id" binding:"required"`
	DirectoryID string `json:"directory_id"`
	Link        string `json:"link" binding:"required"`
}

func offlineLinkAddHandler(offline OfflineManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		input, ok := bindJSON[offlineLinkInput](c)
		if !ok {
			return
		}
		submission, err := offline.AcceptLink(c.Request.Context(), input.AccountID, input.DirectoryID, input.Link)
		accepted(c, submission, err)
	}
}
