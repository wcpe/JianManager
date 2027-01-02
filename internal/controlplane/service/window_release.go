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
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"gorm.io/gorm"
)

// Local test bundles never impersonate a remote Git commit. No exportable
// promotion proof can be generated from an offline bundle.
type WindowBundle struct {
	Digest  string     `json:"digest"`
	Files   []deskFile `json:"files"`
	OrderID uint       `json:"orderId,omitempty"`
}

func (s *ReleaseDesk) windowReady(ctx context.Context, id, actor, target uint, rev uint64, busy string) (model.ServiceWindow, error) {
	var w model.ServiceWindow
	if id == 0 || s.db.WithContext(ctx).Where("id=? AND held_target=? AND owner_id=? AND state=? AND revision=? AND busy=?", id, target, actor, "backed_up", rev, busy).Take(&w).Error != nil || w.ReviewerID == 0 || w.ReviewerID == actor && !s.maySelfReview(actor, target, w.GatewayID) || !s.allowed(w.ReviewerID, target, true) || !s.allowed(w.ReviewerID, w.GatewayID, true) {
		return w, ErrDeskBlocked
	}
	v, e := s.describeWindow(ctx, actor, &w)
	if e != nil || !v.Fresh || !v.Rollable || !v.Blocked || v.Online != nil || *v.EdgeOnline != 0 {
		return w, ErrDeskBlocked
	}
	return w, nil
}

func (s *ReleaseDesk) WindowBundle(ctx context.Context, actor, id, target uint, rev uint64, src []DeskUpload, expected string) (WindowBundle, error) {
	var out WindowBundle
	w, e := s.windowReady(ctx, id, actor, target, rev, "")
	if e != nil {
		return out, e
	}
	i, env, e := s.target(actor, target, false)
	if e != nil || env != "test" || i.Status != model.InstanceStatusStopped || i.PID != 0 {
		return out, ErrDeskBlocked
	}
	generation, e := s.node.Inspect(ctx, i)
	if e != nil {
		return out, ErrDeskBlocked
	}
	items, e := expandUploads(src)
	if e != nil || len(items) == 0 || len(items) > maxDeskEntries {
		return out, gitops.ErrInvalidRequest
	}
	seen := map[string]bool{}
	var total int
	jars := map[string][]byte{}
	for _, item := range items {
		name := item.Path
		if strings.HasSuffix(name, ".jar") && !strings.Contains(name, "/") {
			name = "plugins/" + name
		}
		lower := strings.ToLower(name)
		if !deskAllowed(i, name) || seen[lower] || strings.HasPrefix(lower, "plugins/jmwindow") || strings.HasPrefix(lower, "plugins/serverprobe") {
			return out, gitops.ErrInvalidPath
		}
		seen[lower] = true
		if CheckManagedFileWrite(s.db, i.ID, name) != nil {
			return out, ErrGitOpsManagedFile
		}
		var after deskValue
		if strings.HasSuffix(name, ".jar") {
			jar, err := identifyDeskJar(item.Data)
			key := "plugin:" + strings.ToLower(jar.Plugin)
			if err != nil || path.Dir(name) != "plugins" || seen[key] || key == "plugin:jmwindow" || key == "plugin:serverprobe" {
				return out, ErrInvalidPluginAsset
			}
			seen[key] = true
			after = deskValue{SHA256: jar.SHA256, Jar: &jar}
			jars[name] = item.Data
		} else {
			after, e = deskText(name, string(item.Data))
			if e != nil {
				return out, e
			}
		}
		before, e := s.node.Read(ctx, i, name)
		if e != nil || !validSum(before.SHA256) || before.SHA256 == after.SHA256 {
			return out, gitops.ErrInputChanged
		}
		if before.Jar != nil && (after.Jar == nil || before.Jar.Plugin != after.Jar.Plugin) {
			return out, ErrInvalidPluginAsset
		}
		total += len(before.Text) + len(after.Text)
		if total > gitopsconfig.MaxBytes*2 {
			return out, gitops.ErrPayloadTooLarge
		}
		out.Files = append(out.Files, deskFile{Path: name, Before: before, After: after})
	}
	slices.SortFunc(out.Files, func(a, b deskFile) int { return strings.Compare(a.Path, b.Path) })
	p := deskPlan{WindowID: id, WindowRevision: rev + 1, Generation: generation, NodeID: i.NodeID, Role: i.Role, Binding: deskBinding(i), Files: out.Files}
	out.Digest = deskDigest([]any{actor, id, w.SnapshotID, p})
	if expected == "" {
		return out, nil
	}
	if expected != out.Digest {
		return WindowBundle{}, gitops.ErrInputChanged
	}
	for _, f := range out.Files {
		if f.After.Jar != nil {
			if e = s.ingestJar(ctx, actor, f.Path, jars[f.Path], *f.After.Jar); e != nil {
				return WindowBundle{}, e
			}
		}
	}
	if e = s.preflight(ctx, i, p, actor, 0); e != nil {
		return WindowBundle{}, e
	}
	raw, e := json.Marshal(p)
	if e != nil {
		return WindowBundle{}, ErrDeskBlocked
	}
	o := model.ReleaseOperation{WindowID: id, OwnerID: actor, InstanceID: target, InstanceName: i.Name, Environment: env, Kind: "test", State: "review", Reason: w.Reason, ExpiresAt: time.Now().UTC().Add(30 * time.Minute), Plan: string(raw)}
	o.Digest = operationDigest(&o)
	e = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if w.OrderID != 0 {
			var prev model.ReleaseOperation
			if tx.First(&prev, w.OrderID).Error != nil || slices.Contains([]string{"ready", "review", "running"}, prev.State) {
				return ErrDeskBlocked
			}
		}
		if err := tx.Create(&o).Error; err != nil {
			return err
		}
		r := tx.Model(&model.ServiceWindow{}).Where("id=? AND revision=? AND busy='' AND state='backed_up'", id, rev).Updates(map[string]any{"order_id": o.ID, "revision": rev + 1})
		if r.Error != nil || r.RowsAffected != 1 {
			return gitops.ErrRevisionConflict
		}
		return nil
	})
	if e != nil {
		return WindowBundle{}, e
	}
	out.OrderID = o.ID
	return out, nil
}

// The original approval includes only this exact inverse. Do not touch
// unattempted files, a third value, or an unrelated process generation.
func (s *ReleaseDesk) recoverBundle(ctx context.Context, o *model.ReleaseOperation, p deskPlan, attempted map[string]bool) (uint, string, error) {
	if len(attempted) == 0 || o.ReviewerID == 0 || o.ReviewerID == o.OwnerID && !s.maySelfReview(o.OwnerID, o.InstanceID) || !s.allowed(o.ReviewerID, o.InstanceID, true) {
		return 0, "", ErrDeskBlocked
	}
	i, env, e := s.target(o.OwnerID, o.InstanceID, false)
	if e != nil || env != o.Environment || env != "test" {
		return 0, "", ErrDeskBlocked
	}
	var w model.ServiceWindow
	if s.db.WithContext(ctx).Where("id=? AND order_id=? AND busy='release' AND held_target=?", p.WindowID, o.ID, i.ID).Take(&w).Error != nil || w.TargetBinding != stableWindowBinding(i) {
		return 0, "", ErrDeskBlocked
	}
	v, e := s.describeWindow(ctx, o.OwnerID, &w)
	if e != nil || !v.Fresh || !v.Blocked || !v.Rollable || *v.EdgeOnline != 0 || v.Online != nil && *v.Online != 0 {
		return 0, "", ErrDeskBlocked
	}
	prior, e := s.node.Inspect(ctx, i)
	if e != nil {
		return 0, "", ErrDeskBlocked
	}
	plan := deskPlan{NodeID: i.NodeID, Binding: deskBinding(i), Role: i.Role, Generation: prior, WindowID: w.ID}
	for j := len(p.Files) - 1; j >= 0; j-- {
		f := p.Files[j]
		actual, e := s.node.Read(ctx, i, f.Path)
		if e != nil {
			return 0, "", e
		}
		if actual.SHA256 != f.Before.SHA256 && (!attempted[f.Path] || actual.SHA256 != f.After.SHA256) {
			return 0, "", gitops.ErrInputChanged
		}
		plan.Files = append(plan.Files, deskFile{Path: f.Path, Before: actual, After: f.Before})
	}
	if e = s.preflight(ctx, i, plan, o.OwnerID, o.ReviewerID); e != nil {
		return 0, "", e
	}
	raw, e := json.Marshal(plan)
	if e != nil {
		return 0, "", e
	}
	inverse := model.ReleaseOperation{WindowID: w.ID, OwnerID: o.OwnerID, ReviewerID: o.ReviewerID, InstanceID: i.ID, InstanceName: i.Name, ParentID: o.ID, Kind: "rollback", State: "running", Reason: "Automatic recovery", Environment: env, ExpiresAt: time.Now().UTC().Add(7 * time.Minute), Plan: string(raw)}
	inverse.Digest = operationDigest(&inverse)
	if err := s.db.WithContext(ctx).Create(&inverse).Error; err != nil {
		return 0, "", err
	}
	state, receipt, e := s.apply(ctx, i, &inverse, plan)
	update := map[string]any{"state": state, "receipt": receipt}
	if e != nil || state != "verified" || !validSum(receipt) {
		update["state"] = "failed"
		update["failure"] = "RECHECK_FILES_AND_PROCESS"
		e = ErrDeskBlocked
	} else {
		update["verified_at"] = time.Now().UTC()
	}
	r := s.db.WithContext(ctx).Model(&inverse).Where("state='running'").Updates(update)
	if r.Error != nil || r.RowsAffected != 1 || e != nil {
		return inverse.ID, "", ErrDeskBlocked
	}
	return inverse.ID, receipt, nil
}
