package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc"
)

type deskWorkerFiles struct {
	*jarWorkerStub
	contents []byte
}

func (w *deskWorkerFiles) CheckPathAccess(context.Context, *workerpb.CheckPathAccessRequest, ...grpc.CallOption) (*workerpb.CheckPathAccessResponse, error) {
	return &workerpb.CheckPathAccessResponse{Success: true, Exists: true, Writable: true, Readable: true}, nil
}
func (w *deskWorkerFiles) ReadFile(context.Context, *workerpb.ReadFileRequest, ...grpc.CallOption) (*workerpb.ReadFileResponse, error) {
	return &workerpb.ReadFileResponse{Content: w.contents, TotalSize: int64(len(w.contents))}, nil
}
func (w *deskWorkerFiles) HashFile(context.Context, *workerpb.HashFileRequest, ...grpc.CallOption) (*workerpb.HashFileResponse, error) {
	return &workerpb.HashFileResponse{Sha256: gitops.ManifestDigest(w.contents)}, nil
}
func (w *deskWorkerFiles) WriteFile(_ context.Context, r *workerpb.WriteFileRequest, _ ...grpc.CallOption) (*workerpb.WriteFileResponse, error) {
	if r.Path != "velocity.toml" || r.InstanceUuid != w.instance {
		return nil, ErrDeskBlocked
	}
	w.writes++
	w.contents = r.Content
	return &workerpb.WriteFileResponse{Success: true}, nil
}

func TestDeskNativeWorkerLifecycle(t *testing.T) {
	driver, stub, plan := jarWorkerFixture(t)
	db := driver.inst.db
	ctx := t.Context()
	i, err := driver.inst.GetByID(plan.TargetID)
	require.NoError(t, err)
	var nodeRow model.Node
	require.NoError(t, db.First(&nodeRow, i.NodeID).Error)
	c, ok := driver.inst.pool.Get(nodeRow.UUID)
	require.True(t, ok)
	w := &deskWorkerFiles{jarWorkerStub: stub, contents: []byte("show-max-players = 50")}
	c.Worker = w
	node := &deskWorker{inst: driver.inst, files: driver.files, assets: driver.plugins.asset, catalog: driver.catalog, business: driver.business}
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", i.ID).Update("tags", `["namespace:prod","environment:prod","platform:velocity"]`).Error)
	i, err = driver.inst.GetByID(plan.TargetID)
	require.NoError(t, err)
	const p = "velocity.toml"
	old, err := node.Read(ctx, i, p)
	require.NoError(t, err)
	next, err := deskText(p, "show-max-players = 51")
	require.NoError(t, err)
	prior, err := node.Inspect(ctx, i)
	require.NoError(t, err)
	stub.players = 1
	require.Error(t, node.Stop(ctx, i, prior))
	require.Zero(t, stub.stops)
	stub.players = 0
	require.Error(t, node.Stop(ctx, i, strings.Repeat("a", 64)))
	require.Zero(t, stub.stops)
	require.NoError(t, node.Stop(ctx, i, prior))
	require.Equal(t, 1, stub.stops)
	file := deskFile{Path: p, Before: old, After: next}
	require.NoError(t, node.Write(ctx, i, file))
	require.Equal(t, 1, stub.writes)
	require.Error(t, node.Write(ctx, i, file))
	require.Equal(t, 1, stub.writes)
	require.NoError(t, node.Start(ctx, i))
	driver.inst.bgWG.Wait()
	require.Equal(t, 1, stub.starts)
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", i.ID).Update("p_id", 123).Error)
	after, err := node.Verify(ctx, i, prior, []deskFile{file})
	require.NoError(t, err)
	require.NotEqual(t, prior, after)
}

func TestDeskProductionTerminalIsReadOnly(t *testing.T) {
	db, id := newTerminalTestDB(t, "http://example.invalid:9000")
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", id).Update("tags", `["env:prod"]`).Error)
	svc := NewTerminalService(db, strings.Repeat("k", 32), "")
	r, err := svc.IssueToken(id, "write", "example.invalid", true)
	require.NoError(t, err)
	require.Equal(t, "read", r.Permission)
}

func TestDeskPartialAdditionDoesNotDeleteUnwrittenFile(t *testing.T) {
	driver, stub, plan := jarWorkerFixture(t)
	i, err := driver.inst.GetByID(plan.TargetID)
	require.NoError(t, err)
	n := &deskWorker{inst: driver.inst, files: driver.files, assets: driver.plugins.asset, catalog: driver.catalog, business: driver.business}
	const p = "plugins/Example/sample.yml"
	absent := missingDeskFile(p)
	untouched := deskFile{Path: p, Before: absent, After: absent}
	require.NoError(t, n.Prepare(t.Context(), i, untouched))
	require.Error(t, n.Write(t.Context(), i, untouched))
	require.Zero(t, stub.writes)
	untouched.Before = missingDeskFile("other.yml")
	require.Error(t, n.Prepare(t.Context(), i, untouched))
}
