package grpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/internal/worker/search"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// newSearchServer 构造一个带数据根的 Worker gRPC Server，并注册一个工作目录在 work 的实例。
func newSearchServer(t *testing.T) (*Server, context.Context, string) {
	t.Helper()
	dataDir := t.TempDir()
	root, err := dataroot.Init(dataDir)
	require.NoError(t, err)

	srv := NewServer(process.NewManager(dataDir), "test-node", nil, nil, root)
	ctx := t.Context()

	const uuid = "22222222-2222-2222-2222-222222222222"
	work := filepath.Join(dataDir, "var", "servers", "srv-search")
	require.NoError(t, os.MkdirAll(work, 0o755))
	resp, err := srv.CreateInstance(ctx, &workerpb.CreateInstanceRequest{
		InstanceUuid: uuid,
		Name:         "search",
		StartCommand: "noop",
		WorkDir:      work,
		ProcessType:  "direct",
	})
	require.NoError(t, err)
	require.True(t, resp.Success, resp.Error)
	return srv, ctx, uuid
}

func writeSearchFile(t *testing.T, work, rel, content string) {
	t.Helper()
	p := filepath.Join(work, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

// 结果断言等待同一个首建完成事件。等待预算和取消语义由独立的虚拟时间用例覆盖。
func prepareSearchIndex(t *testing.T, srv *Server, uuid, work string) {
	t.Helper()
	select {
	case <-srv.searchIndexFor(uuid).EnsureBuilding(work):
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
}

func TestSearchFiles_Content(t *testing.T) {
	srv, ctx, uuid := newSearchServer(t)
	inst, ok := srv.manager.GetInstance(uuid)
	require.True(t, ok)
	writeSearchFile(t, inst.WorkDir, "server.properties", "online-mode=false\nmotd=Hi")
	writeSearchFile(t, inst.WorkDir, "logs/latest.log", "online-mode noise in log")
	prepareSearchIndex(t, srv, uuid, inst.WorkDir)

	resp, err := srv.SearchFiles(ctx, &workerpb.SearchFilesRequest{
		InstanceUuid: uuid,
		Query:        "online-mode",
		Mode:         "content",
		MaxResults:   50,
	})
	require.NoError(t, err)
	require.False(t, resp.Indexing)
	require.Len(t, resp.Hits, 1, "logs/ ignored, only server.properties should hit")
	require.Equal(t, "server.properties", resp.Hits[0].Path)
	require.Equal(t, int32(1), resp.Hits[0].Line)
	require.Equal(t, "online-mode=false", resp.Hits[0].Snippet)
}

type waitingIndex struct {
	*search.Index
	done chan struct{}
}

func (i waitingIndex) EnsureBuilding(string) <-chan struct{} { return i.done }
func (i waitingIndex) Ready() bool {
	select {
	case <-i.done:
		return true
	default:
		return false
	}
}

func TestSearchFiles_IndexingThenReady(t *testing.T) {
	work, root := t.TempDir(), t.TempDir()
	writeSearchFile(t, work, "server.properties", "online-mode=false")
	synctest.Test(t, func(t *testing.T) {
		ix := waitingIndex{Index: search.NewIndex(root, "indexing", nil), done: make(chan struct{})}
		req := &workerpb.SearchFilesRequest{Query: "online-mode", Mode: "content", MaxResults: 50}
		start := time.Now()
		resp, err := searchFiles(t.Context(), req, work, ix)
		require.NoError(t, err)
		require.Equal(t, indexFastPathBudget, time.Since(start))
		require.True(t, resp.Indexing)
		require.Empty(t, resp.Hits)

		// 取消一位等待者后，另一位仍能在预算内收到首建完成通知。
		ctx, cancel := context.WithCancel(t.Context())
		go func() { synctest.Wait(); cancel() }()
		resp, err = searchFiles(ctx, req, work, ix)
		require.Equal(t, codes.Canceled, status.Code(err))
		require.Nil(t, resp)
		require.False(t, ix.Ready())
		go func() { synctest.Wait(); close(ix.done) }()
		resp, err = searchFiles(t.Context(), req, work, ix)
		require.NoError(t, err)
		require.False(t, resp.Indexing)
		require.Len(t, resp.Hits, 1)
		require.Equal(t, "server.properties", resp.Hits[0].Path)
	})
}
func TestSearchFiles_CancelBeforeScheduling(t *testing.T) {
	srv, ctx, uuid := newSearchServer(t)
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	resp, err := srv.SearchFiles(ctx, &workerpb.SearchFilesRequest{InstanceUuid: uuid, Query: "needle"})
	require.Equal(t, codes.Canceled, status.Code(err))
	require.Nil(t, resp)
	require.Empty(t, srv.searchIndexes)
}

func TestSearchFiles_FilenameMode(t *testing.T) {
	srv, ctx, uuid := newSearchServer(t)
	inst, _ := srv.manager.GetInstance(uuid)
	writeSearchFile(t, inst.WorkDir, "bukkit.yml", "x")
	writeSearchFile(t, inst.WorkDir, "plugins/Essentials/config.yml", "y")
	prepareSearchIndex(t, srv, uuid, inst.WorkDir)

	resp, err := srv.SearchFiles(ctx, &workerpb.SearchFilesRequest{
		InstanceUuid: uuid,
		Query:        "yml",
		Mode:         "filename",
		MaxResults:   50,
	})
	require.NoError(t, err)
	require.False(t, resp.Indexing)
	paths := []string{}
	for _, h := range resp.Hits {
		paths = append(paths, h.Path)
		require.Equal(t, int32(0), h.Line, "filename mode has no line")
	}
	require.ElementsMatch(t, []string{"bukkit.yml", "plugins/Essentials/config.yml"}, paths)
}

func TestSearchFiles_IncrementalAfterEdit(t *testing.T) {
	srv, ctx, uuid := newSearchServer(t)
	inst, _ := srv.manager.GetInstance(uuid)
	writeSearchFile(t, inst.WorkDir, "a.txt", "findme here")
	prepareSearchIndex(t, srv, uuid, inst.WorkDir)

	resp, err := srv.SearchFiles(ctx, &workerpb.SearchFilesRequest{InstanceUuid: uuid, Query: "findme", Mode: "content"})
	require.NoError(t, err)
	require.Len(t, resp.Hits, 1)

	// 删除文件后再搜，增量应移除命中。
	require.NoError(t, os.Remove(filepath.Join(inst.WorkDir, "a.txt")))
	resp2, err := srv.SearchFiles(ctx, &workerpb.SearchFilesRequest{InstanceUuid: uuid, Query: "findme", Mode: "content"})
	require.NoError(t, err)
	require.Len(t, resp2.Hits, 0)
}

func TestSearchFiles_UnknownInstance(t *testing.T) {
	srv, ctx, _ := newSearchServer(t)
	_, err := srv.SearchFiles(ctx, &workerpb.SearchFilesRequest{InstanceUuid: "no-such", Query: "x"})
	require.Error(t, err)
}

func TestSearchFiles_CustomIgnore(t *testing.T) {
	srv, ctx, uuid := newSearchServer(t)
	srv.SetSearchIgnore([]string{"private/"})
	inst, _ := srv.manager.GetInstance(uuid)
	writeSearchFile(t, inst.WorkDir, "open.txt", "secret KEYWORD")
	writeSearchFile(t, inst.WorkDir, "private/hidden.txt", "secret KEYWORD")
	prepareSearchIndex(t, srv, uuid, inst.WorkDir)

	resp, err := srv.SearchFiles(ctx, &workerpb.SearchFilesRequest{InstanceUuid: uuid, Query: "KEYWORD", Mode: "content"})
	require.NoError(t, err)
	require.Len(t, resp.Hits, 1)
	require.Equal(t, "open.txt", resp.Hits[0].Path)
}
