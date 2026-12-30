package service

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

// TopologyOverview 是只读核对结果，不含代理地址、凭据、命令、运行路径或原始配置。
type TopologyOverview struct {
	Namespace        string        `json:"namespace"`
	SourceCommit     string        `json:"sourceCommit,omitempty"`
	PublishedCommit  string        `json:"publishedCommit,omitempty"`
	Revision         uint64        `json:"revision"`
	GitState         string        `json:"gitState"`
	BeaconState      string        `json:"beaconState"`
	RuntimeState     string        `json:"runtimeState"`
	PublicationState string        `json:"publicationState"`
	Scoped           bool          `json:"scoped"`
	Rows             []TopologyRow `json:"rows"`
	CheckedAt        time.Time     `json:"checkedAt"`
}
type TopologyRow struct {
	ServerID     string         `json:"serverId"`
	InstanceRef  string         `json:"instanceRef,omitempty"`
	InstanceID   uint           `json:"instanceId,omitempty"`
	Kind         string         `json:"kind"`
	Role         string         `json:"role,omitempty"`
	Status       string         `json:"status,omitempty"`
	Desired      *PlacementView `json:"desired,omitempty"`
	Published    *PlacementView `json:"published,omitempty"`
	Online       string         `json:"online"`
	ObservedZone string         `json:"observedZone,omitempty"`
	Identity     string         `json:"identity,omitempty"`
	RegisteredBy []string       `json:"registeredBy"`
	ConnectedTo  []string       `json:"connectedTo"`
	Issues       []string       `json:"issues"`
}
type PlacementView struct {
	Cluster        string   `json:"cluster,omitempty"`
	Region         string   `json:"region,omitempty"`
	Zone           string   `json:"zone,omitempty"`
	LobbyClusterID uint     `json:"lobbyClusterId,omitempty"`
	StableID       string   `json:"stableId,omitempty"`
	Groups         []string `json:"groups,omitempty"`
	Pools          []string `json:"pools,omitempty"`
	State          string   `json:"state"`
}

type desiredReader interface {
	DesiredTopology(context.Context, string) (topology.Manifest, string, error)
}

type topologySources struct {
	git     *topology.Manifest
	current topology.Current
	runtime topology.RuntimeSnapshot
}

func (s *TopologyReleaseService) Namespaces() []string {
	out := slices.Clone(s.namespaces)
	sort.Strings(out)
	return out
}

// 三个来源分别标记可用性。Beacon 不可达时不把实例误判为离线，也不把旧发布当成 Git 期望。
func (s *TopologyReleaseService) Overview(ctx context.Context, ns string, access *UserAccess) (TopologyOverview, error) {
	out := TopologyOverview{Namespace: ns, GitState: "unavailable", BeaconState: "unavailable", RuntimeState: "unavailable", PublicationState: "unknown", Rows: []TopologyRow{}}
	if !s.AllowsNamespace(ns) || access == nil || !access.Can("instance.read") || !access.Can("release.read") {
		return out, ErrTopologyForbidden
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	var inputs topologySources
	if reader, ok := s.manifests.(desiredReader); ok {
		gitCtx, done := context.WithTimeout(ctx, 25*time.Second)
		m, commit, err := reader.DesiredTopology(gitCtx, ns)
		done()
		if err == nil && m.Metadata.Namespace == ns {
			inputs.git = &m
			out.GitState = "ok"
			out.SourceCommit = commit
		} else if errors.Is(err, gitops.ErrTopologyInvalid) || errors.Is(err, gitops.ErrInputChanged) {
			out.GitState = "invalid"
		}
	}
	if s.client != nil {
		state, err := s.client.Current(ctx, ns)
		if err == nil {
			inputs.current = state
			out.BeaconState = "ok"
			out.Revision = state.Revision
			out.PublishedCommit = state.SourceCommit
			if state.Revision == 0 {
				out.PublicationState = "unpublished"
			} else {
				var pub model.TopologyPublication
				rr := s.db.WithContext(ctx).Where("endpoint_digest = ? AND namespace = ? AND namespace_id = ? AND revision = ?", s.client.EndpointDigest(), ns, state.NamespaceID, state.Revision).Limit(1).Find(&pub)
				if rr.Error != nil {
					return out, rr.Error
				}
				if rr.RowsAffected != 1 || pub.ManifestDigest != state.ManifestDigest || pub.SourceCommit != state.SourceCommit || (pub.SourcePath != "" && pub.SourcePath != state.SourcePath) {
					out.PublicationState = "receipt_mismatch"
				} else if inputs.git != nil {
					digest, e := inputs.git.CanonicalDigest()
					if e == nil && digest == state.ManifestDigest && out.SourceCommit == state.SourceCommit {
						out.PublicationState = "matched"
					} else {
						out.PublicationState = "pending"
					}
				}
			}
		} else if errors.Is(err, topology.ErrDrift) {
			out.BeaconState = "conflict"
		}
		live, err := s.client.Runtime(ctx, ns)
		if err == nil {
			inputs.runtime = live
			out.RuntimeState = "ok"
		} else if errors.Is(err, topology.ErrDrift) {
			out.RuntimeState = "conflict"
		}
	}
	allowed, limited, err := s.authz.AccessibleInstanceIDs(access)
	if err != nil {
		return out, err
	}
	out.Scoped = limited
	db := s.db.WithContext(ctx)
	q := db.Model(&model.Instance{}).Select("id", "name", "status", "type", "role", "tags", "server_port", "work_dir")
	if limited {
		q = q.Where("id IN ?", allowed)
	}
	var instances []model.Instance
	if err = q.Find(&instances).Error; err != nil {
		return out, err
	}
	var ids []uint
	for _, i := range instances {
		if inTopologyNamespace(i, ns) {
			ids = append(ids, i.ID)
		}
	}
	var regs []model.ServerRegistration
	if len(ids) > 0 {
		if err = db.Where("proxy_id IN ? AND backend_id IN ? AND enabled = ?", ids, ids, true).Find(&regs).Error; err != nil {
			return out, err
		}
	}
	out.project(inputs, instances, regs)
	out.CheckedAt = time.Now().UTC()
	return out, nil
}

func inTopologyNamespace(i model.Instance, ns string) bool {
	tags := model.ParseTags(i.Tags)
	return slices.Contains(tags, "namespace:"+ns) && slices.Contains(tags, "environment:"+ns)
}
func placementFor(m *topology.Manifest, server topology.Server) *PlacementView {
	p := &PlacementView{Cluster: server.ClusterRef, Zone: server.ZoneRef, LobbyClusterID: server.LobbyClusterID, Groups: slices.Clone(server.RouteGroupRefs), Pools: slices.Clone(server.PoolRefs), State: server.DesiredState}
	sort.Strings(p.Groups)
	sort.Strings(p.Pools)
	if server.ZoneRef != "" {
		for _, c := range m.Spec.Physical.Clusters {
			for _, r := range c.Regions {
				for _, z := range r.Zones {
					if z.Code == server.ZoneRef {
						p.Cluster = c.Code
						p.Region = r.Code
						p.StableID = z.StableID
						return p
					}
				}
			}
		}
	}
	return p
}
func (o *TopologyOverview) project(in topologySources, instances []model.Instance, regs []model.ServerRegistration) {
	byName := map[string][]model.Instance{}
	for _, i := range instances {
		if inTopologyNamespace(i, o.Namespace) {
			byName[i.Name] = append(byName[i.Name], i)
		}
	}
	// 只以 namespace + serverId 对齐两个声明，再用 instanceRef 连接 JM。绝不按显示名猜 serverId。
	rows := map[string]*TopologyRow{}
	row := func(id string) *TopologyRow {
		if rows[id] == nil {
			rows[id] = &TopologyRow{ServerID: id, Online: "unknown", Issues: []string{}, RegisteredBy: []string{}, ConnectedTo: []string{}}
		}
		return rows[id]
	}
	attach := func(m *topology.Manifest, desired bool) {
		if m == nil {
			return
		}
		for _, server := range m.Spec.Servers {
			r := row(server.ServerID)
			if r.InstanceRef != "" && (r.InstanceRef != server.InstanceRef || r.Kind != server.Kind || r.Role != server.ServiceRole) {
				r.Issues = append(r.Issues, "identity")
			}
			if desired || r.InstanceRef == "" {
				r.InstanceRef = server.InstanceRef
				r.Kind = server.Kind
				r.Role = server.ServiceRole
			}
			if desired {
				r.Desired = placementFor(m, server)
			} else {
				r.Published = placementFor(m, server)
			}
		}
	}
	attach(in.git, true)
	attach(in.current.Manifest, false)
	live := map[string]topology.RuntimeNode{}
	for _, n := range in.runtime.Nodes {
		live[n.ServerID] = n
		if !o.Scoped {
			row(n.ServerID)
		}
	}
	bound := map[uint]*TopologyRow{}
	for id, r := range rows {
		local := byName[r.InstanceRef]
		if o.Scoped && (len(local) != 1 || slices.Contains(r.Issues, "identity")) {
			delete(rows, id)
			continue
		}
		switch len(local) {
		case 0:
			r.Issues = append(r.Issues, "jm_missing")
		case 1:
			i := local[0]
			r.InstanceID = i.ID
			r.Status = string(i.Status)
			if string(i.Role) != r.Kind || !gitops.MatchesInstanceEnvironment(i, o.Namespace) {
				r.Issues = append(r.Issues, "identity")
			}
			if prior := bound[i.ID]; prior != nil {
				r.Issues = append(r.Issues, "ambiguous")
				prior.Issues = append(prior.Issues, "ambiguous")
			} else {
				bound[i.ID] = r
			}
		default:
			r.Issues = append(r.Issues, "ambiguous")
		}
		if o.GitState == "ok" && r.Desired == nil {
			r.Issues = append(r.Issues, "git_missing")
		}
		if o.BeaconState == "ok" && r.Published == nil {
			r.Issues = append(r.Issues, "beacon_missing")
		}
		if r.Desired != nil && r.Published != nil && !reflect.DeepEqual(r.Desired, r.Published) {
			r.Issues = append(r.Issues, "placement")
		}
		if o.RuntimeState == "ok" {
			n, ok := live[id]
			if !ok {
				r.Online = "offline"
				if r.Status == string(model.InstanceStatusRunning) || (r.Desired != nil && r.Desired.State == "active") {
					r.Issues = append(r.Issues, "offline")
				}
			} else {
				r.Online = n.Status
				r.ObservedZone = n.Zone
				r.Identity = n.IdentityStatus
				if r.Identity == "" {
					r.Identity = "legacy"
				}
				if r.Identity == "mismatch" || r.Kind == "proxy" && n.Role != "bungee" || r.Kind == "backend" && n.Role != "bukkit" {
					r.Issues = append(r.Issues, "identity")
				}
				if r.Published != nil && (r.Published.Zone != n.Zone || (r.Published.Region != "" && r.Published.Region != n.Group)) {
					r.Issues = append(r.Issues, "runtime_placement")
				}
				if r.Status != "" && r.Status != string(model.InstanceStatusRunning) {
					r.Issues = append(r.Issues, "process")
				}
			}
		}
	}
	for _, reg := range regs {
		proxy, backend := bound[reg.ProxyID], bound[reg.BackendID]
		if proxy == nil || backend == nil || slices.Contains(proxy.Issues, "ambiguous") || slices.Contains(backend.Issues, "ambiguous") {
			continue
		}
		backend.RegisteredBy = append(backend.RegisteredBy, proxy.ServerID)
		if reg.Alias != backend.ServerID {
			backend.Issues = append(backend.Issues, "alias")
		}
	}
	for _, edge := range in.runtime.Edges {
		if r := rows[edge.Target]; r != nil && rows[edge.Source] != nil {
			r.ConnectedTo = append(r.ConnectedTo, edge.Source)
		}
	}
	for _, r := range rows {
		sort.Strings(r.RegisteredBy)
		sort.Strings(r.ConnectedTo)
		if o.RuntimeState == "ok" && !slices.Equal(r.RegisteredBy, r.ConnectedTo) {
			r.Issues = append(r.Issues, "registration")
		}
		if !o.Scoped && r.Kind == "backend" && r.Desired != nil && r.Desired.State == "active" && len(r.RegisteredBy) == 0 {
			r.Issues = append(r.Issues, "unregistered")
		}
		sort.Strings(r.Issues)
		r.Issues = slices.Compact(r.Issues)
		o.Rows = append(o.Rows, *r)
	}
	for _, i := range instances {
		if inTopologyNamespace(i, o.Namespace) && bound[i.ID] == nil && len(byName[i.Name]) == 1 {
			r := TopologyRow{InstanceRef: i.Name, InstanceID: i.ID, Kind: string(i.Role), Status: string(i.Status), Online: "unknown", Issues: []string{}, RegisteredBy: []string{}, ConnectedTo: []string{}}
			if o.GitState == "ok" {
				r.Issues = append(r.Issues, "unmanaged")
			}
			o.Rows = append(o.Rows, r)
		}
	}
	sort.Slice(o.Rows, func(a, b int) bool {
		l, r := o.Rows[a], o.Rows[b]
		if (l.Kind == "proxy") != (r.Kind == "proxy") {
			return l.Kind == "proxy"
		}
		return strings.Compare(l.InstanceRef+"\x00"+l.ServerID, r.InstanceRef+"\x00"+r.ServerID) < 0
	})
}
