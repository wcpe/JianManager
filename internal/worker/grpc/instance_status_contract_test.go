package grpc

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// 同一实例在普通调用、服务端流和客户端流中必须具有一致的缺失语义。
func TestWorkerMissingInstanceRPCStatus(t *testing.T) {
	client, _, _ := startUploadTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const missing = "fixture-missing"
	check := func(_ any, err error) {
		t.Helper()
		if code := status.Code(err); code != codes.NotFound {
			t.Errorf("缺失实例状态码为 %s，预期 NotFound", code)
		}
	}
	check(client.GetInstanceStatus(ctx, &workerpb.InstanceActionRequest{InstanceUuid: missing}))
	check(client.GetInstanceMetrics(ctx, &workerpb.GetInstanceMetricsRequest{InstanceUuid: missing}))
	check(client.GetInstanceResourceSnapshot(ctx, &workerpb.GetInstanceResourceSnapshotRequest{InstanceUuid: missing}))
	check(client.GetInstanceEnv(ctx, &workerpb.GetInstanceEnvRequest{InstanceUuid: missing}))
	check(client.ListFiles(ctx, &workerpb.ListFilesRequest{InstanceUuid: missing}))
	check(client.ReadFile(ctx, &workerpb.ReadFileRequest{InstanceUuid: missing}))
	check(client.WriteFile(ctx, &workerpb.WriteFileRequest{InstanceUuid: missing}))
	check(client.HashFile(ctx, &workerpb.HashFileRequest{InstanceUuid: missing}))
	check(client.DeleteFile(ctx, &workerpb.DeleteFileRequest{InstanceUuid: missing}))
	check(client.RenameFile(ctx, &workerpb.RenameFileRequest{InstanceUuid: missing}))
	check(client.SearchFiles(ctx, &workerpb.SearchFilesRequest{InstanceUuid: missing}))
	check(client.ListArchiveEntries(ctx, &workerpb.ListArchiveEntriesRequest{InstanceUuid: missing}))
	check(client.ReadArchiveEntry(ctx, &workerpb.ReadArchiveEntryRequest{InstanceUuid: missing}))
	check(client.DecompileClass(ctx, &workerpb.DecompileClassRequest{InstanceUuid: missing}))
	check(client.ListConfigFiles(ctx, &workerpb.ListConfigFilesRequest{InstanceUuid: missing}))
	check(client.ReadConfig(ctx, &workerpb.ReadConfigRequest{InstanceUuid: missing}))
	check(client.WriteConfig(ctx, &workerpb.WriteConfigRequest{InstanceUuid: missing}))

	file, err := client.DownloadFile(ctx, &workerpb.DownloadFileRequest{InstanceUuid: missing, Path: "server.properties"})
	require.NoError(t, err)
	check(file.Recv())
	archive, err := client.DownloadArchive(ctx, &workerpb.DownloadArchiveRequest{InstanceUuid: missing})
	require.NoError(t, err)
	check(archive.Recv())

	upload, err := client.UploadFile(ctx)
	require.NoError(t, err)
	require.NoError(t, upload.Send(&workerpb.UploadFileChunk{InstanceUuid: missing, Path: "server.properties"}))
	check(upload.CloseAndRecv())
}

func TestWorkerStoppedInstanceRPCContract(t *testing.T) {
	client, uuid, _ := startUploadTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	list, err := client.ListInstances(ctx, &workerpb.ListInstancesRequest{})
	require.NoError(t, err)
	require.Len(t, list.Instances, 1)
	require.Equal(t, uuid, list.Instances[0].InstanceUuid)
	state, err := client.GetInstanceStatus(ctx, &workerpb.InstanceActionRequest{InstanceUuid: uuid})
	require.NoError(t, err)
	require.Equal(t, "STOPPED", state.State)
	require.Equal(t, state.State, list.Instances[0].State)
	env, err := client.GetInstanceEnv(ctx, &workerpb.GetInstanceEnvRequest{InstanceUuid: uuid})
	require.NoError(t, err)
	require.False(t, env.Available)
	require.Empty(t, env.Env)
	require.NotEmpty(t, env.Note)

	_, err = client.IssueTerminalToken(ctx, &workerpb.IssueTerminalTokenRequest{})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestWorkerConfigRPCContract(t *testing.T) {
	client, uuid, workDir := startUploadTestServer(t)
	// 测试服务未注入生产环境的数据根，需准备实际配置工作目录。
	require.NoError(t, os.MkdirAll(workDir, 0o755))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const path, content = "server.properties", "max-players=12\n"
	validate, err := client.ValidateConfig(ctx, &workerpb.ValidateConfigRequest{InstanceUuid: uuid, Path: path, Content: content})
	require.NoError(t, err)
	require.True(t, validate.GetValidation().GetValid())
	written, err := client.WriteConfig(ctx, &workerpb.WriteConfigRequest{InstanceUuid: uuid, Path: path, Content: content})
	require.NoError(t, err)
	require.True(t, written.Success, "%s %s", written.ErrorCode, written.Error)
	require.NotEmpty(t, written.ActualHash)
	index, err := client.ListConfigFiles(ctx, &workerpb.ListConfigFilesRequest{InstanceUuid: uuid})
	require.NoError(t, err)
	require.Len(t, index.Files, 1)
	require.Equal(t, path, index.Files[0].Path)
	config, err := client.ReadConfig(ctx, &workerpb.ReadConfigRequest{InstanceUuid: uuid, Path: path})
	require.NoError(t, err)
	require.Equal(t, path, config.Model)
	require.True(t, config.GetValidation().GetValid())
	require.Len(t, config.Fields, 1)
	require.Equal(t, "max-players", config.Fields[0].Key)
	require.Equal(t, "12", config.Fields[0].Value)
}
