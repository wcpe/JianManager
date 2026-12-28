package grpc

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// 双向共用 WorkerService，但实例操作与实时日志只由 Worker 实现。
// 直接走生成的接口验证一元和流式调用均遵守 gRPC 的未实现契约。
func TestControlPlaneWorkerOnlyMethods(t *testing.T) {
	var handler workerpb.WorkerServiceServer = NewControlPlaneHandler(nil, nil)
	t.Run("unary", func(t *testing.T) {
		reply, err := handler.StartInstance(t.Context(), &workerpb.InstanceActionRequest{})
		require.Nil(t, reply)
		require.Equal(t, codes.Unimplemented, status.Code(err))
	})
	t.Run("stream", func(t *testing.T) {
		err := handler.LogTailLive(&workerpb.LogTailRequest{}, nil)
		require.Equal(t, codes.Unimplemented, status.Code(err))
	})
}
