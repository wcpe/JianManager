package router

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/testutil/memdb"
)

// 首帧完成或写失败时由客户端断开，测试不依赖真实网络时间。
type playerStreamWriter struct {
	*httptest.ResponseRecorder
	cancel       context.CancelFunc
	disconnected bool
}

func (w *playerStreamWriter) Write(data []byte) (int, error) {
	if w.disconnected {
		w.cancel()
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(data)
}

func (w *playerStreamWriter) Flush() {
	w.ResponseRecorder.Flush()
	w.cancel()
}

func TestPlayerStreamInitialFrame(t *testing.T) {
	db := memdb.Open(t)
	svc := service.NewPlayerEventService(nil, db)
	t.Cleanup(svc.Stop)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(middleware.CtxAccess, &service.UserAccess{IsPlatformAdmin: true})
	})
	handler := NewPlayerHandler(nil, svc, service.NewAuthzService(db), nil)
	handler.RegisterRoutes(router.Group(""))
	request := func(t *testing.T, path string, disconnected bool) *httptest.ResponseRecorder {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		w := &playerStreamWriter{httptest.NewRecorder(), cancel, disconnected}
		router.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
		require.NotErrorIs(t, ctx.Err(), context.DeadlineExceeded)
		return w.ResponseRecorder
	}
	const path = "/instances/1/players/events"
	// 没有建表时查库失败。建表后空库才是实例不存在。
	t.Run("读取失败", func(t *testing.T) {
		require.Equal(t, http.StatusInternalServerError, request(t, path, false).Code)
	})
	require.NoError(t, db.AutoMigrate(&model.Instance{}))
	require.Equal(t, http.StatusNotFound, request(t, path, false).Code)
	instance := &model.Instance{Name: "player-test", UUID: "player-events-instance", NodeID: 1}
	require.NoError(t, db.Create(instance).Error)
	require.Equal(t, uint(1), instance.ID)

	w := request(t, path, false)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, w.Flushed)
	require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
	frame, end, ok := strings.Cut(w.Body.String(), "\n\n")
	require.True(t, ok)
	require.Empty(t, end)
	event, payload, ok := strings.Cut(frame, "\ndata: ")
	require.True(t, ok)
	require.Equal(t, "event: init", event)
	require.JSONEq(t, `{"connected":false,"players":[]}`, payload)

	closed := request(t, path, true)
	require.False(t, closed.Flushed, "首帧写入失败后不应继续 Flush")
}
