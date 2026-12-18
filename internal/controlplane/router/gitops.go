package router

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func registerGitOps(api, protected *gin.RouterGroup, svc *gitops.Service, audit *service.AuditService) {
	api.POST("/gitops/github/webhook", func(c *gin.Context) {
		accepted, err := svc.Webhook(c.Request.Context(), c.GetHeader("X-GitHub-Event"), c.GetHeader("X-Hub-Signature-256"), c.GetHeader("X-GitHub-Delivery"), c.Request.Body)
		if err != nil {
			sourceError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"accepted": accepted})
	})

	group := protected.Group("/gitops/source", func(c *gin.Context) {
		access := getAccess(c)
		if access == nil || !access.IsPlatformAdmin {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
			return
		}
		c.Next()
	})
	group.GET("", func(c *gin.Context) {
		src, err := svc.Source(c.Request.Context())
		if err != nil {
			sourceError(c, err)
			return
		}
		c.JSON(http.StatusOK, src)
	})
	group.PUT("", func(c *gin.Context) {
		b, err := decodeGitOpsBinding(c)
		if err != nil {
			recordSourceAction(c, audit, "gitops.source.bind", 0, err)
			sourceError(c, err)
			return
		}
		action := "gitops.source.bind"
		if !b.Enabled {
			action = "gitops.source.disable"
		}
		src, err := svc.Save(c.Request.Context(), b)
		if err != nil {
			recordSourceAction(c, audit, action, b.Revision, err)
			sourceError(c, err)
			return
		}
		recordSourceAction(c, audit, action, src.Revision, nil)
		c.JSON(http.StatusOK, src)
	})
	group.GET("/branches", func(c *gin.Context) {
		q, err := url.ParseQuery(c.Request.URL.RawQuery)
		if err != nil {
			sourceError(c, gitops.ErrInvalidRequest)
			return
		}
		for key, values := range q {
			if len(values) != 1 || (key != "owner" && key != "repo" && key != "tokenEnv" && key != "page") {
				sourceError(c, gitops.ErrInvalidRequest)
				return
			}
		}
		page := 1
		if q.Has("page") {
			page, err = strconv.Atoi(q.Get("page"))
			if err != nil {
				sourceError(c, gitops.ErrInvalidRequest)
				return
			}
		}
		result, err := svc.Branches(c.Request.Context(), q.Get("owner"), q.Get("repo"), q.Get("tokenEnv"), page)
		if err != nil {
			sourceError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	group.POST("/sync", func(c *gin.Context) {
		err := svc.Sync(c.Request.Context())
		recordSourceAction(c, audit, "gitops.source.sync", 0, err)
		if err != nil {
			sourceError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"accepted": true})
	})
}

func recordSourceAction(c *gin.Context, audit *service.AuditService, action string, revision uint64, err error) {
	if audit == nil {
		return
	}
	detail := "{}"
	if revision != 0 {
		detail = marshalAuditDetail(gin.H{"revision": revision})
	}
	code := ""
	if err != nil {
		code = string(gitops.ErrorCode(err))
	}
	audit.RecordResultSafe(currentUserID(c), action, "gitops_source", "1", detail, c.ClientIP(), err == nil, code)
}

// 必须区分显式停用与漏填 enabled，且拒绝重复键、未知键、空值和尾随 JSON。
func decodeGitOpsBinding(c *gin.Context) (model.GitOpsBinding, error) {
	var b model.GitOpsBinding
	fields := map[string]any{"revision": &b.Revision, "owner": &b.Owner, "repo": &b.Repo, "branch": &b.Branch,
		"enabled": &b.Enabled, "pollSeconds": &b.PollSeconds, "tokenEnv": &b.TokenEnv, "webhookEnv": &b.WebhookEnv}
	// 先读到上限后一个字节，避免解码器提前返回，让尾随内容和分块请求也遵守同一上限。
	const maxBindingBytes = 16 << 10
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBindingBytes+1))
	if len(data) > maxBindingBytes {
		return b, gitops.ErrPayloadTooLarge
	}
	if err != nil || !utf8.Valid(data) {
		return b, gitops.ErrInvalidRequest
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return b, gitops.ErrInvalidRequest
	}
	for d.More() {
		k, err := d.Token()
		key, ok := k.(string)
		if err != nil || !ok || fields[key] == nil {
			return b, gitops.ErrInvalidRequest
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil || string(raw) == "null" || json.Unmarshal(raw, fields[key]) != nil {
			return b, gitops.ErrInvalidRequest
		}
		delete(fields, key)
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') || len(fields) != 0 || d.Decode(new(any)) != io.EOF {
		return b, gitops.ErrInvalidRequest
	}
	return b, nil
}

func sourceError(c *gin.Context, err error) {
	code := gitops.ErrorCode(err)
	status := http.StatusBadGateway
	switch code {
	case gitops.ErrInvalidRequest:
		status = http.StatusBadRequest
	case gitops.ErrSignature:
		status = http.StatusUnauthorized
	case gitops.ErrNotFound:
		status = http.StatusNotFound
	case gitops.ErrSourceChanged, gitops.ErrSourceDisabled:
		status = http.StatusConflict
	case gitops.ErrPayloadTooLarge:
		status = http.StatusRequestEntityTooLarge
	case gitops.ErrReferenceUnavailable:
		status = http.StatusUnprocessableEntity
	case gitops.ErrInternal:
		status = http.StatusInternalServerError
	}
	c.JSON(status, gin.H{"error": code})
}
