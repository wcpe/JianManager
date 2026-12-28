package grpc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/worker/search"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// indexFastPathBudget 是未就绪首查的「小目录快路径」等待预算：
// 后台构建在此预算内完成则本次即同步出结果（小目录不退化）；否则返回 indexing=true。
const indexFastPathBudget = 200 * time.Millisecond

// SearchFiles 对实例工作目录做全文搜索或文件名快速打开。
//
// 每实例一份本地持久倒排索引（落数据根 var/index/，不进 CP DB）。每次查询前先增量更新
// 索引（扫描 + 指纹比对：新增/变化重索引、删除移除），再查询返回命中文件+行+片段。
// mode=filename 时走文件名子串匹配（行号为 0）。
func (s *Server) SearchFiles(ctx context.Context, req *workerpb.SearchFilesRequest) (*workerpb.SearchFilesResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	inst, exists := s.manager.GetInstance(req.InstanceUuid)
	if !exists {
		return nil, instanceNotFound(req.InstanceUuid)
	}
	if inst.WorkDir == "" {
		return nil, fmt.Errorf("实例未设置工作目录")
	}
	if s.root == nil {
		return nil, fmt.Errorf("数据根未初始化，无法建立搜索索引")
	}

	return searchFiles(ctx, req, inst.WorkDir, s.searchIndexFor(req.InstanceUuid))
}

type fileSearchIndex interface {
	Ready() bool
	EnsureBuilding(string) <-chan struct{}
	Update(string) (int, error)
	SearchContent(string, string, int) (search.Result, error)
	SearchFilename(string, int) search.Result
}

func searchFiles(ctx context.Context, req *workerpb.SearchFilesRequest, workDir string, ix fileSearchIndex) (*workerpb.SearchFilesResponse, error) {
	// 单次请求只等待自己的快路径预算。首建是共享任务，不能随某个调用方取消。
	if !ix.Ready() {
		select {
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		case <-ix.EnsureBuilding(workDir):
		case <-time.After(indexFastPathBudget):
			if err := ctx.Err(); err != nil {
				return nil, status.FromContextError(err).Err()
			}
			if !ix.Ready() {
				return &workerpb.SearchFilesResponse{Indexing: true}, nil
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	// 一般扫描失败沿用已有索引。已移除的实例不能重新创建索引或返回历史结果。
	if _, err := ix.Update(workDir); errors.Is(err, fs.ErrClosed) {
		return nil, instanceNotFound(req.InstanceUuid)
	}
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	var res search.Result
	switch req.Mode {
	case "filename":
		res = ix.SearchFilename(req.Query, int(req.MaxResults))
	default: // content（含空串，默认全文）
		var err error
		res, err = ix.SearchContent(workDir, req.Query, int(req.MaxResults))
		if err != nil {
			return nil, fmt.Errorf("全文搜索失败: %w", err)
		}
	}

	hits := make([]*workerpb.SearchHit, 0, len(res.Hits))
	for _, h := range res.Hits {
		hits = append(hits, &workerpb.SearchHit{
			Path:    h.Path,
			Line:    int32(h.Line),
			Snippet: h.Snippet,
		})
	}
	return &workerpb.SearchFilesResponse{Hits: hits, Truncated: res.Truncated}, nil
}

// searchIndexFor 取（或懒创建）某实例的搜索索引对象。索引对象持有自己的锁，跨查询复用。
func (s *Server) searchIndexFor(instanceUUID string) *search.Index {
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	if ix, ok := s.searchIndexes[instanceUUID]; ok {
		return ix
	}
	ix := search.NewIndex(s.root.IndexDir(), instanceUUID, s.searchIgnore)
	s.searchIndexes[instanceUUID] = ix
	return ix
}
