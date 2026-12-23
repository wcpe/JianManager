package grpc

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestNodeChannelWorldBackupRequiresTrustedChannel(t *testing.T) {
	channel := nodeChannel{
		normal:    nil,
		sensitive: func() (grpc.ClientConnInterface, bool) { return nil, false },
	}
	_, err := channel.route(workerpb.WorkerService_CreateWorldBackup_FullMethodName)
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
}
