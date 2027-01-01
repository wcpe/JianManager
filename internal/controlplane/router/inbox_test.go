package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestInboxIndependentApprovalAndTask(t *testing.T) {
	db := setupTestDB(t)
	auth := service.NewAuthzService(db)
	notifications := service.NewNotificationService(db)
	feed := service.NewNotificationFeedService(db, notifications, service.NewAlertService(db))
	approvals := service.NewApprovalService(db)
	tasks := service.NewTaskService(db)
	tasks.SetNotificationService(notifications)
	executor := service.NewApprovalExecutor(db, approvals, tasks)
	const kind = "sample.review"
	done := make(chan struct{})
	defer func() {
		select {
		case <-done:
		default:
			close(done)
		}
	}()
	executor.RegisterAdapter(kind, func(ctx context.Context, _ *model.ApprovalTicket, _ map[string]any) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return nil
		}
	})
	// Two sessions with independent views. No Worker, catalog or release add-on.
	actor := uint(2)
	router := gin.New()
	group := router.Group("/api/v1", func(c *gin.Context) {
		c.Set("access", &service.UserAccess{UserID: actor, IsPlatformAdmin: true})
	})
	registerInbox(group, feed, auth, executor)
	h := NewApprovalHandler(approvals, executor, nil)
	h.RegisterAdminRoutes(group, group)
	read := func(view string) service.InboxResponse {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/inbox?view="+view, nil))
		require.Equal(t, 200, w.Code)
		require.NotContains(t, w.Body.String(), "private-content")
		var out service.InboxResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return out
	}
	tk, _, err := approvals.SubmitApproval(service.SubmitApprovalParams{ApplicantUserID: 1, ApplicantKind: model.ApprovalApplicantHuman, Action: kind, TargetType: "sample", TargetID: "1", Reason: "private-content", Payload: map[string]any{"key": "private-content"}})
	require.NoError(t, err)
	require.Equal(t, 1, read("summary").Pending)
	require.Len(t, read("todo").Items, 1)
	actor = 1
	require.Zero(t, read("summary").Pending)
	actor = 2
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/approvals/%d/approve", tk.ID), nil))
	require.Equal(t, 200, w.Code)
	require.Eventually(t, func() bool {
		var row model.Task
		return db.Where("approval_id = ?", tk.ID).First(&row).Error == nil && row.State == model.TaskStateRunning
	}, 5*time.Second, 20*time.Millisecond)
	actor = 1
	require.Equal(t, 1, read("summary").Active)
	require.Len(t, read("active").Items, 1)
	close(done)
	require.Eventually(t, func() bool {
		n, e := notifications.UnreadCount(1)
		return e == nil && n == 1
	}, 5*time.Second, 20*time.Millisecond)
	out := read("pipelines")
	require.Len(t, out.Items, 1)
	require.Equal(t, "succeeded", out.Items[0].State)
	require.Len(t, out.Items[0].Steps, 1)
	require.Equal(t, "succeeded", out.Items[0].Steps[0].State)
	require.Zero(t, read("summary").Active)
	require.Zero(t, read("summary").Pending)
	require.Error(t, executor.Execute(t.Context(), tk.ID))
	require.False(t, executor.Supports("gitops.delivery.apply"))

}
