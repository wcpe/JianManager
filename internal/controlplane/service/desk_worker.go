package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"gorm.io/gorm"
)

// The panel stores a closed snapshot. Only this driver contacts the Worker,
// always through its existing authenticated reverse tunnel.
type deskWorker struct {
	inst     *InstanceService
	files    *FileService
	assets   *AssetService
	catalog  *ArtifactCatalogService
	business *BusinessService
}

func NewReleaseDesk(db *gorm.DB, ws *gitops.WorkspaceService, src *gitops.Service, inst *InstanceService, files *FileService, assets *AssetService, catalog *ArtifactCatalogService, business *BusinessService, allowed func(uint, uint, bool) bool) *ReleaseDesk {
	return &ReleaseDesk{db: db, files: files, ws: ws, source: src, assets: assets, catalog: catalog, node: &deskWorker{inst, files, assets, catalog, business}, allowed: allowed}
}

func (n *deskWorker) bound(i *model.Instance) (*model.Instance, *cpgrpc.Client, error) {
	now, node, err := n.files.getInstanceAndNode(i.ID)
	if err != nil || now.UUID != i.UUID || now.NodeID != i.NodeID || now.Name != i.Name || now.WorkDir != i.WorkDir || now.ServerPort != i.ServerPort || now.Tags != i.Tags || now.StartCommand != i.StartCommand || now.Role != i.Role || now.Type != i.Type || now.RuntimeDriftPID != 0 || now.ImportState != "" || now.ProcessType != model.ProcessTypeDaemon || now.ProcessType != i.ProcessType || deskEnvironment(now) == "" {
		return nil, nil, ErrDeskBlocked
	}
	c, ok := n.inst.pool.Get(node.UUID)
	if !ok || c.Worker == nil || c.SafeLifecycle == nil {
		return nil, nil, ErrNodeNotConnected
	}
	return now, c, nil
}
func (n *deskWorker) Inspect(ctx context.Context, i *model.Instance) (string, error) {
	now, c, e := n.bound(i)
	if e != nil {
		return "", e
	}
	if now.Status != model.InstanceStatusRunning && now.Status != model.InstanceStatusStopped {
		return "", ErrDeskBlocked
	}
	r, e := jarLifecycle(ctx, now, c)
	if e != nil || now.Status == model.InstanceStatusRunning && (r.StoppedOperationId != "" || now.PID <= 0) || now.Status == model.InstanceStatusStopped && now.PID != 0 {
		return "", ErrDeskBlocked
	}
	return jarGeneration(now, r.ProcessId), nil
}

func (n *deskWorker) jarBlob(ctx context.Context, v deskValue) ([]byte, error) {
	if v.Jar == nil || v.Jar.SHA256 != v.SHA256 || !validSum(v.SHA256) {
		return nil, ErrInvalidPluginAsset
	}
	var a model.Asset
	if n.inst.db.WithContext(ctx).Where("type = ? AND sha256 = ?", model.AssetTypePlugin, v.SHA256).First(&a).Error != nil || a.Size <= 0 || a.Size > MaxPluginUploadBytes {
		return nil, ErrInvalidPluginAsset
	}
	var b bytes.Buffer
	if err := n.assets.readCatalogBlob(ctx, &a, &b); err != nil {
		return nil, ErrInvalidPluginAsset
	}
	m, e := identifyDeskJar(b.Bytes())
	if e != nil || m != *v.Jar {
		return nil, ErrInvalidPluginAsset
	}
	return b.Bytes(), nil
}

func (n *deskWorker) Read(ctx context.Context, i *model.Instance, name string) (deskValue, error) {
	var empty deskValue
	if !deskAllowed(i, name) {
		return empty, gitops.ErrInvalidPath
	}
	if _, _, err := n.bound(i); err != nil {
		return empty, err
	}
	access, e := n.files.CheckPathAccess(i.ID, name)
	if e == nil && !access.Exists && access.Reason == "路径不存在" && (!strings.HasSuffix(name, ".jar") || deskEnvironment(i) == "test") {
		if err := CheckManagedFileWrite(n.inst.db, i.ID, name); err != nil {
			return empty, err
		}
		return missingDeskFile(name), nil
	}
	if e != nil || access.IsDir || !access.Exists {
		return empty, ErrDeskBlocked
	}
	if !strings.HasSuffix(name, ".jar") {
		result, e := n.files.ReadFileWindow(i.ID, name, 0)
		if e != nil || result.Truncated {
			return empty, ErrDeskBlocked
		}
		return deskText(name, string(result.Content))
	}
	hash, e := n.files.HashFile(i.ID, name)
	if e != nil || !validSum(hash) {
		return empty, ErrDeskBlocked
	}
	var a model.Asset
	if n.inst.db.WithContext(ctx).Where("type = ? AND sha256 = ?", model.AssetTypePlugin, hash).First(&a).Error != nil {
		// Capture the original, including a legacy plugin never registered in the
		// catalog. It is never reconstructed from an untrusted version string.
		stream, e := n.files.DownloadFile(ctx, i.ID, name)
		if e != nil {
			return empty, e
		}
		var data bytes.Buffer
		for {
			if ctx.Err() != nil {
				return empty, ctx.Err()
			}
			chunk, e := stream.Recv()
			if e == io.EOF {
				break
			}
			if e != nil || chunk.TotalSize > MaxPluginUploadBytes || len(chunk.Content) > MaxPluginUploadBytes-data.Len() {
				return empty, ErrInvalidPluginAsset
			}
			data.Write(chunk.Content)
		}
		if gitops.ManifestDigest(data.Bytes()) != hash {
			return empty, ErrPluginCASConflict
		}
		if _, err := identifyDeskJar(data.Bytes()); err != nil {
			return empty, err
		}
		asset, e := n.assets.Ingest(&data, IngestParams{Type: model.AssetTypePlugin, Filename: path.Base(name), ExpectedSHA256: hash})
		if e != nil {
			return empty, e
		}
		a = *asset
	}
	if a.Size <= 0 || a.Size > MaxPluginUploadBytes {
		return empty, ErrInvalidPluginAsset
	}
	var buf bytes.Buffer
	if n.assets.readCatalogBlob(ctx, &a, &buf) != nil {
		return empty, ErrInvalidPluginAsset
	}
	j, e := identifyDeskJar(buf.Bytes())
	if e != nil || j.SHA256 != hash {
		return empty, ErrInvalidPluginAsset
	}
	return deskValue{SHA256: hash, Jar: &j}, nil
}

func (n *deskWorker) Prepare(ctx context.Context, i *model.Instance, f deskFile) error {
	if _, _, e := n.bound(i); e != nil {
		return e
	}
	if f.After.Missing && f.Before.Missing {
		// A later addition was never written. Preserve its absence as a CAS guard;
		// equal hashes prevent the executor from dispatching a write or delete.
		if f.Before != missingDeskFile(f.Path) || f.After != f.Before {
			return ErrDeskBlocked
		}
		return CheckManagedFileWrite(n.inst.db, i.ID, f.Path)
	}
	if f.After.Missing || f.Before.Missing {
		if (f.After.Jar != nil || f.Before.Jar != nil) && deskEnvironment(i) != "test" || CheckManagedFileWrite(n.inst.db, i.ID, f.Path) != nil {
			return ErrDeskBlocked
		}
		if f.After.Missing {
			if f.After != missingDeskFile(f.Path) {
				return ErrDeskBlocked
			}
			return nil
		}
		if f.Before != missingDeskFile(f.Path) {
			return ErrDeskBlocked
		}
	}
	if f.After.Jar != nil {
		if f.Before.Missing {
			if i.Status == model.InstanceStatusRunning {
				if n.receiptInstalled(i) {
					pulse, err := n.pulse(ctx, i)
					if err != nil {
						return err
					}
					for _, v := range pulse.Plugins {
						if strings.EqualFold(v.Name, f.After.Jar.Plugin) {
							return ErrInvalidPluginAsset
						}
					}
					_, err = n.jarBlob(ctx, f.After)
					return err
				}
				plugins, e := n.business.RuntimePlugins(ctx, i.ID)
				if e != nil || !plugins.Available || plugins.InstanceID != i.ID || plugins.PID != i.PID {
					return ErrDeskBlocked
				}
				for _, p := range plugins.Plugins {
					if strings.EqualFold(p.Name, f.After.Jar.Plugin) {
						return ErrInvalidPluginAsset
					}
				}
			}
		} else if _, e := n.jarBlob(ctx, f.Before); e != nil {
			return e
		}
		_, e := n.jarBlob(ctx, f.After)
		return e
	}
	// Field-managed plugins must always go through the existing field projection.
	// Do not replace their complete document, even by emergency request.
	if strings.HasPrefix(f.Path, "plugins/") {
		if err := CheckManagedFileWrite(n.inst.db, i.ID, f.Path); err != nil {
			return err
		}
	}
	if deskConfig(f.Path, f.After.Text) != nil || gitops.ManifestDigest([]byte(f.After.Text)) != f.After.SHA256 {
		return ErrDeskBlocked
	}
	return nil
}

func (n *deskWorker) Write(ctx context.Context, i *model.Instance, f deskFile) error {
	defer n.inst.acquireInstanceOperation(i.ID)()
	if err := n.Prepare(ctx, i, f); err != nil {
		return err
	}
	if f.Before.Missing && f.After.Missing {
		return ErrDeskBlocked
	}
	body := []byte(f.After.Text)
	if f.After.Jar != nil {
		var err error
		body, err = n.jarBlob(ctx, f.After)
		if err != nil {
			return err
		}
	}
	if f.Before.Missing {
		v, e := n.Read(ctx, i, f.Path)
		if e != nil || v != f.Before {
			return ErrDeskBlocked
		}
	} else {
		actual, e := n.files.HashFile(i.ID, f.Path)
		if e != nil || actual != f.Before.SHA256 {
			return ErrPluginCASConflict
		}
	}
	current, c, e := n.bound(i)
	if e != nil || !deskAllowed(current, f.Path) || ctx.Err() != nil || current.Status != i.Status || current.LifecycleRevision != i.LifecycleRevision {
		return ErrDeskBlocked
	}
	if current.Status == model.InstanceStatusStopped {
		if current.PID != 0 {
			return ErrDeskBlocked
		}
	} else if current.Status != model.InstanceStatusRunning || f.After.Jar != nil {
		return ErrDeskBlocked
	}
	if _, err := jarLifecycle(ctx, current, c); err != nil {
		return err
	}
	if f.After.Missing {
		// Only the inverse of a recorded addition may retire a path.
		if current.Status != model.InstanceStatusStopped {
			return ErrDeskBlocked
		}
		return n.files.DeleteFile(i.ID, f.Path)
	}
	if f.After.Jar != nil {
		return uploadToWorker(ctx, c.Worker, i.UUID, f.Path, bytes.NewReader(body))
	}
	// This narrowly scoped writer is called only after the persisted operation
	// has been claimed. It never unmanages a path or changes its drift baseline.
	out, err := c.Worker.WriteFile(ctx, &workerpb.WriteFileRequest{InstanceUuid: i.UUID, Path: f.Path, Content: body})
	if err != nil || !out.GetSuccess() {
		return ErrDeskBlocked
	}
	return nil
}

var (
	errPlayerCountUnavailable = errors.New("player count unavailable")
	errPlayersOnline          = errors.New("players still connected")
)

func (n *deskWorker) Stop(ctx context.Context, i *model.Instance, prior string) error {
	defer n.inst.acquireInstanceOperation(i.ID)()
	now, c, err := n.bound(i)
	if err != nil || now.Status != model.InstanceStatusRunning || deskBinding(now) != deskBinding(i) || longOpInFlightGate(n.inst.db, i.ID) != nil {
		return ErrDeskBlocked
	}
	if err = n.inst.preflightStartContext(ctx, now); err != nil {
		return err
	}
	r, e := jarLifecycle(ctx, now, c)
	if e != nil || r.StoppedOperationId != "" || jarGeneration(now, r.ProcessId) != prior {
		return ErrDeskBlocked
	}
	met, e := c.Worker.GetInstanceMetrics(ctx, &workerpb.GetInstanceMetricsRequest{InstanceUuid: i.UUID, ServerPort: int32(i.ServerPort)})
	if e != nil || met == nil || !met.PlayersAvailable || met.OnlinePlayers < 0 {
		return errPlayerCountUnavailable
	}
	if met.OnlinePlayers != 0 {
		return errPlayersOnline
	}
	budget := delegateRPCTimeout("stop", n.inst.gracefulStopTimeoutSeconds())
	if err = beginLifecycle(n.inst.db.WithContext(ctx), now, model.InstanceStatusStopping, budget); err != nil {
		return err
	}
	now.Status = model.InstanceStatusStopping
	op := uuid.NewString()
	limited, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	target := SafeReleasePlan{InstanceUUID: i.UUID, Port: i.ServerPort}
	stopped, err := c.SafeLifecycle.Stop(limited, &workerpb.SafeStopRequest{Target: target.target(), ExpectedProcessId: r.ProcessId, OperationId: op, ValidUntilMs: time.Now().Add(5 * time.Second).UnixMilli()})
	if err != nil || !receiptCurrent(stopped, target) || stopped.State != "STOPPED" || stopped.StoppedOperationId != op || stopped.ProcessId != r.ProcessId {
		reconcileLifecycleObservation(n.inst.db, c.Worker, now, "发布停服待核对")
		return ErrDeskBlocked
	}
	completeLifecycle(n.inst.db, c.Worker, now, model.InstanceStatusStopped)
	fresh, c, e := n.bound(i)
	if e != nil || fresh.Status != model.InstanceStatusStopped || fresh.LifecycleRevision != now.LifecycleRevision || fresh.PID != 0 {
		return ErrDeskBlocked
	}
	receipt, e := jarLifecycle(ctx, fresh, c)
	if e != nil || receipt.StoppedOperationId != op || receipt.ProcessId != r.ProcessId {
		return ErrDeskBlocked
	}
	*i = *fresh
	return nil
}
func (n *deskWorker) Start(ctx context.Context, i *model.Instance) error {
	return n.start(ctx, i, false)
}
func (n *deskWorker) start(ctx context.Context, i *model.Instance, standalone bool) error {
	return n.inst.startWithGuard(i.ID, i.NodeID, func(current *model.Instance) error {
		now, c, err := n.bound(i)
		if err != nil || (!standalone && current.Status != model.InstanceStatusStopped) || !canColdStart(current) || deskBinding(current) != deskBinding(i) || deskBinding(current) != deskBinding(now) {
			return ErrDeskBlocked
		}
		if !standalone {
			if _, err = jarLifecycle(ctx, now, c); err != nil {
				return err
			}
		}
		return beginLifecycle(n.inst.db.WithContext(ctx), current, model.InstanceStatusStarting, delegateRPCTimeout("start", n.inst.gracefulStopTimeoutSeconds()))
	})
}

func (n *deskWorker) Verify(ctx context.Context, i *model.Instance, prior string, files []deskFile) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
		current, c, err := n.bound(i)
		if err != nil {
			return "", err
		}
		if current.Status == model.InstanceStatusStarting {
			continue
		}
		if current.Status != model.InstanceStatusRunning {
			return "", ErrDeskBlocked
		}
		gen, e := n.Inspect(ctx, current)
		if e != nil || gen == prior {
			continue
		}
		health, e := c.Worker.GetInstanceMetrics(ctx, &workerpb.GetInstanceMetricsRequest{InstanceUuid: i.UUID, ServerPort: int32(i.ServerPort)})
		if e != nil || health == nil || !health.PlayersAvailable {
			continue
		}
		if slicesHaveJar(files) && n.receiptInstalled(current) {
			pulse, err := n.pulse(ctx, current)
			if err != nil {
				continue
			}
			if err = verifyLoaded(files, pulse.Plugins); err != nil {
				return "", err
			}
		} else if slicesHaveJar(files) {
			report, e := n.business.RuntimePlugins(ctx, i.ID)
			if e != nil || !report.Available || report.PID != current.PID || report.InstanceID != current.ID {
				continue
			}
			for _, file := range files {
				if file.After.Missing && file.Before.Jar != nil {
					for _, p := range report.Plugins {
						if strings.EqualFold(p.Name, file.Before.Jar.Plugin) {
							return "", ErrDeskBlocked
						}
					}
				}
				if j := file.After.Jar; j != nil {
					ok := false
					for _, plug := range report.Plugins {
						if plug.Name == j.Plugin && plug.Version == j.Version && plug.Enabled {
							ok = true
						}
					}
					if !ok {
						return "", ErrDeskBlocked
					}
				}
			}
		}
		for _, file := range files {
			if file.After.Missing {
				actual, e := n.Read(ctx, i, file.Path)
				if e != nil || actual != file.After {
					return "", ErrDeskBlocked
				}
				continue
			}
			hash, err := n.files.HashFile(i.ID, file.Path)
			if err != nil || hash != file.After.SHA256 {
				return "", ErrDeskBlocked
			}
		}
		if after, e := n.Inspect(ctx, current); e != nil || after != gen {
			return "", ErrDeskBlocked
		}
		return gen, nil
	}
}
func slicesHaveJar(files []deskFile) bool {
	for _, f := range files {
		if f.After.Jar != nil || f.Before.Jar != nil {
			return true
		}
	}
	return false
}
