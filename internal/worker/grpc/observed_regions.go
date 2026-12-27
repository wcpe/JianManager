package grpc

import (
	"context"
	"encoding/json"
	"time"

	"github.com/wcpe/JianManager/internal/worker/metrics"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	// 回退只读探针已有的内存快照，工具和空参数固定，不接受外部输入。
	observedStatusRequest = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"server_status","arguments":{}}}`
	observedStatusTimeout = time.Second
	// 回执还包含与区域无关的服务器信息，先限制整个信封，再由解析器限制区域数据。
	observedStatusMaxBytes = 1 << 20
)

type observedRegionRead struct {
	done     chan struct{}
	snapshot *workerpb.ObservedRegionSnapshot
}

func (s *Server) readObservedRegions(ctx context.Context, instance string) *workerpb.ObservedRegionSnapshot {
	budget := observedStatusTimeout
	if deadline, ok := ctx.Deadline(); ok {
		// 给普通指标的序列化和返回留出时间，不能因可选区域数据耗尽整次请求预算。
		if remaining := time.Until(deadline) - 100*time.Millisecond; remaining < budget {
			budget = remaining
		}
	}
	if budget <= 0 || ctx.Err() != nil || s.bridge == nil {
		return nil
	}
	session, ok := s.bridge.CommandSession(instance)
	if !ok {
		return nil
	}
	if session.NotFolia() {
		return &workerpb.ObservedRegionSnapshot{Freshness: "not_folia"}
	}
	wait, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	read := &observedRegionRead{done: make(chan struct{})}
	if existing, loaded := s.observedRegionReads.LoadOrStore(session, read); loaded {
		read = existing.(*observedRegionRead)
	} else {
		// 桥的回执计时从写完才开始。独立限制调用方的等待时间，但写出结束前保留在途标记。
		go func() {
			defer close(read.done)
			defer s.observedRegionReads.Delete(session)
			// 另一轮读取可能恰好在首次判定与登记之间结束，成为领读者后再看一次。
			if session.NotFolia() {
				read.snapshot = &workerpb.ObservedRegionSnapshot{Freshness: "not_folia"}
				return
			}
			result, _, err := probeSessionRoundTrip(session, "mcp", observedStatusRequest, budget)
			if err == nil && result.Success && result.Error == "" {
				read.snapshot = observedRegionsFromMCP(result.Output)
				if read.snapshot.GetFreshness() == "not_folia" {
					session.MarkNotFolia()
				}
			}
		}()
	}
	select {
	case <-wait.Done():
		return nil
	case <-read.done:
		if current, connected := s.bridge.CommandSession(instance); !connected || current != session {
			return nil
		}
		return read.snapshot
	}
}

func observedRegionsFromMCP(output string) *workerpb.ObservedRegionSnapshot {
	if len(output) == 0 || len(output) > observedStatusMaxBytes {
		return nil
	}
	// 真实回执的首个文本块才是状态对象。只解开这一层，不把诊断正文放入指标或日志。
	var rpc struct {
		Error  *json.RawMessage `json:"error"`
		Result struct {
			IsError bool             `json:"isError"`
			Error   *json.RawMessage `json:"error"`
			Content [1]struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(output), &rpc) != nil || rpc.Error != nil || rpc.Result.IsError || rpc.Result.Error != nil {
		return nil
	}
	content := rpc.Result.Content[0]
	if content.Type != "text" || content.Text == "" {
		return nil
	}
	return metrics.ObservedRegionSnapshotFromStatus(json.RawMessage(content.Text))
}
