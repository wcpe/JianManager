package service

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// NewWorkerJarDriver 只通过现有反向隧道读写实例。缺少安全生命周期接口时阻断，不降级为普通停服。
func NewWorkerJarDriver(inst *InstanceService, plugins *PluginService, catalog *ArtifactCatalogService,
	nodes *NodeRuntimeService, business *BusinessService, files *FileService) JarDeliveryDriver {
	return &workerJarDriver{inst: inst, plugins: plugins, catalog: catalog, nodes: nodes, business: business, files: files}
}

type workerJarDriver struct {
	inst     *InstanceService
	plugins  *PluginService
	catalog  *ArtifactCatalogService
	nodes    *NodeRuntimeService
	business *BusinessService
	files    *FileService
	stops    sync.Map // 只允许接续本进程亲自核实的停止。控制面重启后不能猜测并续发。
}

type jarStopProof struct {
	plan                                    JarPlan
	operation, process, node, instance, dir string
	port                                    int
	revision                                uint64
}

func jarTestProxy(i *model.Instance, p JarPlan) bool {
	if i == nil || p.TargetID == 0 || p.NodeID == 0 || p.AssetID == 0 || p.VersionID == 0 || i.ID != p.TargetID || i.NodeID != p.NodeID ||
		i.WorkDir == "" || i.UUID == "" || i.Type != model.InstanceTypeMinecraftJava || i.Role != model.InstanceRoleProxy ||
		i.ProcessType != model.ProcessTypeDaemon || i.RuntimeDriftPID != 0 || i.ImportState != "" || i.ServerPort <= 0 || i.ServerPort > 65535 ||
		!safeRuntimePluginField(p.Plugin) || !safeRuntimePluginField(p.Version) || !validSum(p.SHA256) ||
		p.Filename != p.Plugin+".jar" || validatePluginFileName("plugins", p.Filename) != nil {
		return false
	}
	tags := model.ParseTags(i.Tags)
	for _, wanted := range []string{"environment:test", "namespace:test", "platform:velocity"} {
		prefix, _, _ := strings.Cut(wanted, ":")
		found := false
		for _, tag := range tags {
			if strings.HasPrefix(tag, prefix+":") {
				if found || tag != wanted {
					return false
				}
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (d *workerJarDriver) target(ctx context.Context, p JarPlan) (*model.Instance, *cpgrpc.Client, error) {
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if d.inst == nil || d.inst.pool == nil || d.files == nil || d.plugins == nil || d.business == nil || d.catalog == nil || d.nodes == nil {
		return nil, nil, ErrDeliveryExecutionMissing
	}
	i, n, err := d.files.getInstanceAndNode(p.TargetID)
	if err != nil || !jarTestProxy(i, p) || n.UUID == "" {
		return nil, nil, ErrDeliveryManifestChanged
	}
	c, ok := d.inst.pool.Get(n.UUID)
	if !ok || c.Worker == nil || c.SafeLifecycle == nil {
		return nil, nil, ErrNodeNotConnected
	}
	return i, c, nil
}

// 包括业务代次、绑定及端口。守护进程 PID 可能跨多代 Java 进程保持不变。
func jarGeneration(i *model.Instance, process string) string {
	return gitops.ManifestDigest([]byte(fmt.Sprintf("%s\x00%s\x00%d\x00%s\x00%s", i.UUID, i.Node.UUID, i.ServerPort, i.WorkDir, process)))
}

func jarLifecycle(ctx context.Context, i *model.Instance, c *cpgrpc.Client) (*workerpb.SafeLifecycleReceipt, error) {
	limited, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	plan := SafeReleasePlan{InstanceUUID: i.UUID, Port: i.ServerPort}
	r, err := c.SafeLifecycle.Inspect(limited, plan.target())
	if err != nil || !receiptCurrent(r, plan) || r.State != string(i.Status) {
		return nil, ErrSafeReleaseBlocked
	}
	return r, nil
}

func (d *workerJarDriver) inspect(ctx context.Context, p JarPlan) (JarObservation, *model.Instance, *cpgrpc.Client, *workerpb.SafeLifecycleReceipt, error) {
	var none JarObservation
	i, c, err := d.target(ctx, p)
	if err != nil {
		return none, nil, nil, nil, err
	}
	if i.Status != model.InstanceStatusRunning && i.Status != model.InstanceStatusStopped {
		return none, nil, nil, nil, ErrSafeReleaseBlocked
	}
	before, err := jarLifecycle(ctx, i, c)
	if err != nil {
		return none, nil, nil, nil, err
	}
	sum, err := d.files.HashFile(p.TargetID, "plugins/"+p.Filename)
	if err != nil || !validSum(sum) {
		return none, nil, nil, nil, ErrPluginCASConflict
	}
	latest, client, err := d.target(ctx, p)
	if err != nil || i.LifecycleRevision != latest.LifecycleRevision || i.Node.UUID != latest.Node.UUID ||
		i.UUID != latest.UUID || i.WorkDir != latest.WorkDir || i.Status != latest.Status || i.ServerPort != latest.ServerPort {
		return none, nil, nil, nil, ErrDeliveryManifestChanged
	}
	after, err := jarLifecycle(ctx, latest, client)
	if err != nil || after.ProcessId != before.ProcessId || after.StoppedOperationId != before.StoppedOperationId || ctx.Err() != nil {
		return none, nil, nil, nil, ErrSafeReleaseBlocked
	}
	out := JarObservation{SHA256: sum, Stopped: i.Status == model.InstanceStatusStopped}
	if out.Stopped {
		expected := jarStopProof{p, after.StoppedOperationId, after.ProcessId, i.Node.UUID, i.UUID, i.WorkDir, i.ServerPort, i.LifecycleRevision}
		if proof, ok := d.stops.Load(p.TargetID); !ok || proof != expected || latest.PID != 0 || after.StoppedOperationId == "" {
			return none, nil, nil, nil, ErrSafeReleaseBlocked
		}
	} else {
		if latest.PID <= 0 || after.StoppedOperationId != "" {
			return none, nil, nil, nil, ErrSafeReleaseBlocked
		}
		out.Generation = jarGeneration(latest, after.ProcessId)
	}
	return out, latest, client, after, nil
}

func (d *workerJarDriver) Inspect(ctx context.Context, p JarPlan) (JarObservation, error) {
	o, _, _, _, err := d.inspect(ctx, p)
	return o, err
}

func (d *workerJarDriver) Distribute(ctx context.Context, p JarPlan) error {
	if _, _, err := d.target(ctx, p); err != nil {
		return err
	}
	r, err := d.catalog.Distribute(ctx, d.nodes, p.VersionID, p.NodeID)
	if err != nil || r == nil || r.SHA256 != p.SHA256 || r.NodeID != p.NodeID || r.VersionID != p.VersionID || r.Size <= 0 {
		return ErrCatalogDistribution
	}
	return ctx.Err()
}

func (d *workerJarDriver) Stop(ctx context.Context, p JarPlan, expected JarObservation) error {
	if _, _, err := d.target(ctx, p); err != nil {
		return err
	}
	defer d.inst.acquireInstanceOperation(p.TargetID)()
	i, _, err := d.target(ctx, p)
	if err != nil || i.Status != model.InstanceStatusRunning || expected.Stopped || !validSum(expected.Generation) || !validSum(expected.SHA256) {
		return ErrSafeReleaseBlocked
	}
	if longOpInFlightGate(d.inst.db, p.TargetID) != nil || d.inst.preflightStartContext(ctx, i) != nil {
		return ErrSafeReleaseBlocked
	}
	current, i, c, r, err := d.inspect(ctx, p)
	if err != nil || current != expected {
		return ErrDeliveryManifestChanged
	}
	metricsCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	m, err := c.Worker.GetInstanceMetrics(metricsCtx, &workerpb.GetInstanceMetricsRequest{InstanceUuid: i.UUID, ServerPort: int32(i.ServerPort)})
	cancel()
	if err != nil || m == nil || !m.PlayersAvailable || m.OnlinePlayers != 0 || ctx.Err() != nil {
		return ErrSafeReleaseBlocked
	}
	// 节点在自己的操作锁内再次核对代次和在线人数，超时或回执不完整均不重发。
	budget := delegateRPCTimeout("stop", d.inst.gracefulStopTimeoutSeconds())
	if err = beginLifecycle(d.inst.db.WithContext(ctx), i, model.InstanceStatusStopping, budget); err != nil {
		return ErrSafeReleaseBlocked
	}
	i.Status = model.InstanceStatusStopping
	op := uuid.NewString()
	plan := SafeReleasePlan{InstanceUUID: i.UUID, Port: i.ServerPort}
	limited, done := context.WithTimeout(ctx, budget)
	defer done()
	result, err := c.SafeLifecycle.Stop(limited, &workerpb.SafeStopRequest{Target: plan.target(), ExpectedProcessId: r.ProcessId, OperationId: op, ValidUntilMs: time.Now().Add(5 * time.Second).UnixMilli()})
	if err != nil || !receiptCurrent(result, plan) || result.State != "STOPPED" || result.StoppedOperationId != op || result.ProcessId != r.ProcessId {
		reconcileLifecycleObservation(d.inst.db, c.Worker, i, "联合交付停服待核对")
		return ErrSafeReleaseBlocked
	}
	completeLifecycle(d.inst.db, c.Worker, i, model.InstanceStatusStopped)
	d.stops.Store(p.TargetID, jarStopProof{p, op, r.ProcessId, i.Node.UUID, i.UUID, i.WorkDir, i.ServerPort, i.LifecycleRevision})
	now, err := d.Inspect(ctx, p)
	if err != nil || !now.Stopped || now.SHA256 != expected.SHA256 {
		return ErrSafeReleaseBlocked
	}
	return nil
}

func (d *workerJarDriver) Install(ctx context.Context, p JarPlan, expected string) error {
	if _, _, err := d.target(ctx, p); err != nil {
		return err
	}
	if d.plugins.asset == nil || !validSum(expected) {
		return ErrInvalidPluginAsset
	}
	a, err := d.plugins.asset.GetByID(p.AssetID)
	if err != nil || a.Type != model.AssetTypePlugin || a.Filename != p.Filename || a.SHA256 != p.SHA256 || a.Size <= 0 || a.Size > MaxPluginUploadBytes {
		return ErrInvalidPluginAsset
	}
	// 仅读已校验的内容寻址资产，不以客户端提供的文件名选版。复用插件流式上传。
	var data bytes.Buffer
	if d.plugins.asset.readCatalogBlob(ctx, a, &data) != nil || int64(data.Len()) != a.Size || gitops.ManifestDigest(data.Bytes()) != p.SHA256 {
		return ErrChecksumMismatch
	}
	defer d.inst.acquireInstanceOperation(p.TargetID)()
	now, i, c, _, err := d.inspect(ctx, p)
	if err != nil || !now.Stopped || now.SHA256 != expected || ctx.Err() != nil {
		return ErrPluginCASConflict
	}
	if expected == p.SHA256 {
		return nil
	}
	limited, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err = uploadToWorker(limited, c.Worker, i.UUID, "plugins/"+p.Filename, &data); err != nil {
		return ErrCatalogDistribution
	}
	verify, err := d.Inspect(ctx, p)
	if err != nil || !verify.Stopped || verify.SHA256 != p.SHA256 {
		return ErrChecksumMismatch
	}
	return nil
}

func (d *workerJarDriver) Start(ctx context.Context, p JarPlan) error {
	if _, _, err := d.target(ctx, p); err != nil {
		return err
	}
	before, err := d.Inspect(ctx, p)
	if err != nil || !before.Stopped || before.SHA256 != p.SHA256 {
		return ErrSafeReleaseBlocked
	}
	err = d.inst.startWithGuard(p.TargetID, p.NodeID, func(i *model.Instance) error {
		stopped, current, _, _, err := d.inspect(ctx, p)
		if err != nil || before != stopped || i.LifecycleRevision != current.LifecycleRevision || i.UUID != current.UUID || i.WorkDir != current.WorkDir || ctx.Err() != nil {
			return ErrSafeReleaseBlocked
		}
		return beginLifecycle(d.inst.db.WithContext(ctx), i, model.InstanceStatusStarting, delegateRPCTimeout("start", d.inst.gracefulStopTimeoutSeconds()))
	})
	if err != nil {
		return ErrSafeReleaseBlocked
	}
	d.stops.Delete(p.TargetID)
	return nil
}

func (d *workerJarDriver) Confirm(ctx context.Context, p JarPlan, previous string) (JarObservation, error) {
	var empty JarObservation
	if !validSum(previous) {
		return empty, ErrDeliveryManifestChanged
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		i, _, err := d.target(ctx, p)
		if err != nil {
			return empty, err
		}
		switch i.Status {
		case model.InstanceStatusStarting:
		case model.InstanceStatusRunning:
			if i.PID <= 0 {
				break
			}
			obs, err := d.Inspect(ctx, p)
			if err != nil || obs.Stopped || obs.SHA256 != p.SHA256 || obs.Generation == previous {
				return empty, ErrDeliveryManifestChanged
			}
			reply, err := d.business.RuntimePlugins(ctx, p.TargetID)
			if err != nil {
				return empty, ErrSafeReleaseBlocked
			}
			if !reply.Available {
				break
			}
			if reply.InstanceID != i.ID || reply.PID != i.PID {
				return empty, ErrSafeReleaseBlocked
			}
			for _, entry := range reply.Plugins {
				if entry.Name != p.Plugin {
					continue
				}
				if !entry.Enabled || entry.Version != p.Version {
					return empty, ErrDeliveryManifestChanged
				}
				after, err := d.Inspect(ctx, p)
				if err != nil || after != obs {
					return empty, ErrDeliveryManifestChanged
				}
				return after, nil
			}
			return empty, ErrSafeReleaseBlocked
		default:
			return empty, ErrSafeReleaseBlocked
		}
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-ticker.C:
		}
	}
}
