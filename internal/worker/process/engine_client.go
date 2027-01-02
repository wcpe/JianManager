package process

import (
	"context"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/client"
)

// dockerAPI 只保留 Worker 实际调用的客户端操作，隔离 SDK 对流、等待通道和列表的封装。
type dockerAPI interface {
	DockerDaemon(context.Context) (string, error)
	dockerImageClient
	ServerVersion(context.Context, client.ServerVersionOptions) (client.ServerVersionResult, error)
	ContainerCreate(context.Context, client.ContainerCreateOptions) (client.ContainerCreateResult, error)
	ContainerInspect(context.Context, string) (container.InspectResponse, error)
	ContainerList(context.Context, client.ContainerListOptions) ([]container.Summary, error)
	ContainerAttach(context.Context, string, client.ContainerAttachOptions) (client.HijackedResponse, error)
	ContainerStart(context.Context, string, client.ContainerStartOptions) error
	ContainerStop(context.Context, string, client.ContainerStopOptions) error
	ContainerKill(context.Context, string, string) error
	ContainerRemove(context.Context, string, client.ContainerRemoveOptions) error
	ContainerWait(context.Context, string, container.WaitCondition) (<-chan container.WaitResponse, <-chan error)
	ContainerStats(context.Context, string, bool) (client.ContainerStatsResult, error)
}

type engineClient struct{ *client.Client }

func (c engineClient) DockerDaemon(ctx context.Context) (string, error) {
	result, err := c.Client.Info(ctx, client.InfoOptions{})
	if err != nil {
		return "", err
	}
	if dockerDigest(c.Client.DaemonHost()) != dockerEngineDigest() {
		return "", errDockerBinding
	}
	return result.Info.ID, nil
}

func (c engineClient) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	r, err := c.Client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	return r.Container, err
}
func (c engineClient) ContainerList(ctx context.Context, opts client.ContainerListOptions) ([]container.Summary, error) {
	r, err := c.Client.ContainerList(ctx, opts)
	return r.Items, err
}
func (c engineClient) ContainerAttach(ctx context.Context, id string, opts client.ContainerAttachOptions) (client.HijackedResponse, error) {
	r, err := c.Client.ContainerAttach(ctx, id, opts)
	return r.HijackedResponse, err
}
func (c engineClient) ContainerStart(ctx context.Context, id string, opts client.ContainerStartOptions) error {
	_, err := c.Client.ContainerStart(ctx, id, opts)
	return err
}
func (c engineClient) ContainerStop(ctx context.Context, id string, opts client.ContainerStopOptions) error {
	_, err := c.Client.ContainerStop(ctx, id, opts)
	return err
}
func (c engineClient) ContainerRemove(ctx context.Context, id string, opts client.ContainerRemoveOptions) error {
	_, err := c.Client.ContainerRemove(ctx, id, opts)
	return err
}
func (c engineClient) ContainerKill(ctx context.Context, id, signal string) error {
	_, err := c.Client.ContainerKill(ctx, id, client.ContainerKillOptions{Signal: signal})
	return err
}
func (c engineClient) ContainerStats(ctx context.Context, id string, stream bool) (client.ContainerStatsResult, error) {
	return c.Client.ContainerStats(ctx, id, client.ContainerStatsOptions{Stream: stream, IncludePreviousSample: true})
}
func (c engineClient) ContainerWait(ctx context.Context, id string, condition container.WaitCondition) (<-chan container.WaitResponse, <-chan error) {
	wait := c.Client.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: condition})
	return wait.Result, wait.Error
}
func (c engineClient) ImageList(ctx context.Context, opts client.ImageListOptions) ([]image.Summary, error) {
	r, err := c.Client.ImageList(ctx, opts)
	return r.Items, err
}
func (c engineClient) ImagePull(ctx context.Context, ref string, opts client.ImagePullOptions) error {
	stream, err := c.Client.ImagePull(ctx, ref, opts)
	if err != nil {
		return err
	}
	// HTTP 200 之后还可能有层下载、解包或校验失败。Wait 解码消息并关闭响应体。
	if err := stream.Wait(ctx); err != nil {
		return err
	}
	return ctx.Err()
}
func (c engineClient) ImageRemove(ctx context.Context, ref string, opts client.ImageRemoveOptions) ([]image.DeleteResponse, error) {
	r, err := c.Client.ImageRemove(ctx, ref, opts)
	return r.Items, err
}
