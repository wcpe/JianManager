package service

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// SourceView deliberately omits credentials, repository paths and hostnames.
type SourceView struct {
	State    string `json:"state"`
	Commit   string `json:"commit"`
	Revision uint64 `json:"revision"`
	Mirror   bool   `json:"mirror"`
}

func (s *ReleaseDesk) SourceView(ctx context.Context) (SourceView, error) {
	if s.source == nil {
		return SourceView{}, ErrDeskBlocked
	}
	src, e := s.source.Source(ctx)
	if e != nil {
		return SourceView{}, e
	}
	v := SourceView{State: "unbound", Mirror: s.source.Mirror()}
	if src != nil {
		v.Revision = src.Revision
		v.State = src.State
		if src.Enabled && src.State == "ready" {
			v.Commit = src.Commit
		}
	}
	return v, nil
}

func (s *ReleaseDesk) sourceTest(ctx context.Context, i *model.Instance, in DeskRequest) (map[string]deskValue, error) {
	if s.source == nil || len(in.Paths) == 0 || len(in.Paths) > maxDeskEntries || in.WorkspaceID != 0 || len(in.Commit) != 40 || in.Proof != nil || in.ParentID != 0 || in.Live {
		return nil, gitops.ErrInvalidRequest
	}
	src, e := s.source.Source(ctx)
	if e != nil || src == nil || !src.Enabled || src.State != "ready" || src.Branch != "main" || src.Commit != in.Commit || in.SourceRevision == 0 || in.SourceRevision != src.Revision {
		return nil, gitops.ErrSourceChanged
	}
	selected := map[string]bool{}
	var list []deskFile
	keys := map[string]bool{}
	for _, name := range in.Paths {
		lower := strings.ToLower(name)
		if !deskAllowed(i, name) || keys[lower] || strings.HasPrefix(lower, "plugins/jmwindow") || strings.HasPrefix(lower, "plugins/serverprobe") {
			return nil, gitops.ErrInvalidPath
		}
		keys[lower] = true
		if path.Ext(name) == ".jar" {
			selected[repoJar("test", i.Name, name)] = true
		}
		list = append(list, deskFile{Path: name})
	}
	if len(selected) > 0 {
		locks, err := s.source.ReadImportFiles(ctx, *src, func(k string) bool { return selected[k] })
		if err != nil {
			return nil, err
		}
		plugins := map[string]bool{}
		for index, f := range list {
			if path.Ext(f.Path) != ".jar" {
				continue
			}
			var j DeskJar
			raw := locks[repoJar("test", i.Name, f.Path)]
			if json.Unmarshal([]byte(raw), &j) != nil || !safeRuntimePluginField(j.Plugin) || !safeRuntimePluginField(j.Version) || !validSum(j.SHA256) || plugins[strings.ToLower(j.Plugin)] {
				return nil, ErrInvalidPluginAsset
			}
			plugins[strings.ToLower(j.Plugin)] = true
			list[index].After = deskValue{SHA256: j.SHA256, Jar: &j}
		}
	}
	head, values, err := s.approvedFiles(ctx, i, list)
	if err != nil {
		return nil, err
	}
	latest, err := s.SourceView(ctx)
	if err != nil || head != in.Commit || latest.Commit != in.Commit || latest.Revision != in.SourceRevision {
		return nil, gitops.ErrSourceChanged
	}
	return values, nil
}

// Retain the selected canary. Rotate among distinct nodes without changing
// relative order within a node. No omitted or newly discovered targets.
func (s *ReleaseDesk) spread(actor uint, ids []uint) ([]uint, error) {
	order := []uint{}
	queues := map[uint][]uint{}
	for _, id := range ids {
		i, _, err := s.target(actor, id, false)
		if err != nil {
			return nil, err
		}
		if _, ok := queues[i.NodeID]; !ok {
			order = append(order, i.NodeID)
		}
		queues[i.NodeID] = append(queues[i.NodeID], id)
	}
	out := make([]uint, 0, len(ids))
	for len(out) < len(ids) {
		for _, node := range order {
			if len(queues[node]) > 0 {
				out = append(out, queues[node][0])
				queues[node] = queues[node][1:]
			}
		}
	}
	return out, nil
}
func (s *ReleaseDesk) nodeReady(ctx context.Context, i *model.Instance) error {
	if _, real := s.node.(*deskWorker); !real {
		return nil
	}
	var n model.Node
	if s.db.WithContext(ctx).First(&n, i.NodeID).Error != nil || n.Maintenance || n.Status != model.NodeStatusOnline || n.LastHeartbeat == nil || time.Since(*n.LastHeartbeat) > 90*time.Second || time.Until(*n.LastHeartbeat) > time.Minute {
		return ErrDeskBlocked
	}
	return nil
}

// Scheduling is an explicit operator action authorizing one exact test
// wave. Never automatically advance the next wave or a protected deployment.
func (s *ReleaseDesk) scheduleWave(ctx context.Context, v WaveDetail, in WaveAction) error {
	now := time.Now().UTC()
	if v.Environment != "test" || v.Kind != "test" || !slices.Contains([]string{"ready", "paused"}, v.State) || v.Position >= len(v.Orders) || v.Confirmation == "" || in.Confirmation != v.Confirmation || in.RunAt == nil || !in.RunAt.After(now) || in.RunAt.After(now.Add(24*time.Hour)) {
		return gitops.ErrInvalidRequest
	}
	for _, o := range v.next() {
		if o.State != "ready" || !in.RunAt.Before(o.ExpiresAt) || o.ReviewerID == 0 || o.ReviewerID == v.OwnerID && !s.maySelfReview(o.OwnerID, o.InstanceID) || !s.allowed(o.ReviewerID, o.InstanceID, true) {
			return gitops.ErrForbidden
		}
	}
	run := in.RunAt.UTC().Truncate(time.Second)
	r := s.db.WithContext(ctx).Model(&model.ReleaseWave{}).Where("id=? AND position=? AND state=? AND digest=?", v.ID, v.Position, v.State, v.Digest).Updates(map[string]any{"state": "scheduled", "run_at": run})
	if r.Error != nil || r.RowsAffected != 1 {
		return gitops.ErrRevisionConflict
	}
	return nil
}
func (s *ReleaseDesk) RunSchedule(ctx context.Context) {
	timer := time.NewTicker(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-timer.C:
			s.dispatchDue(ctx, t.UTC())
		}
	}
}
func (s *ReleaseDesk) dispatchDue(ctx context.Context, now time.Time) {
	var rows []model.ReleaseWave
	if s.db.WithContext(ctx).Where("state=? AND environment=? AND run_at<=?", "scheduled", "test", now).Order("run_at,id").Limit(20).Find(&rows).Error != nil {
		return
	}
	for _, r := range rows {
		if stamp := time.Now().UTC(); stamp.After(now) {
			now = stamp
		}
		if ctx.Err() != nil {
			return
		}
		v, e := s.Wave(ctx, r.OwnerID, r.ID)
		if e == nil && r.RunAt != nil && now.Sub(*r.RunAt) < 5*time.Minute && v.State == "scheduled" && v.RunAt != nil && v.RunAt.Equal(*r.RunAt) && v.Position == r.Position {
			_, e = s.WaveAct(ctx, r.OwnerID, r.ID, "next", WaveAction{Digest: r.Digest, Position: r.Position, Confirmation: v.Confirmation, scheduled: r.RunAt})
			if e == nil {
				continue
			}
		}
		s.db.WithContext(ctx).Model(&model.ReleaseWave{}).Where("id=? AND state=? AND run_at=? AND position=?", r.ID, "scheduled", r.RunAt, r.Position).Update("state", "blocked")
	}
}
