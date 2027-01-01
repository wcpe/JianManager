package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ArchiveInput struct {
	ArchiveID    uint   `json:"archiveId"`
	Source       uint   `json:"source"`
	Destination  uint   `json:"destination"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	JDKID        uint   `json:"jdkId"`
	Reason       string `json:"reason"`
	Revision     uint64 `json:"revision"`
	Confirmation string `json:"confirmation"`
	Digest       string `json:"digest"`
	Acknowledge  bool   `json:"acknowledge"`
	TokenID      uint   `json:"-"`
}
type ArchiveJobView struct {
	model.ArchiveJob
	Confirmation string `json:"confirmation"`
}
type retiredSource struct {
	inst     model.Instance
	snapshot model.InstanceSnapshot
	ref      *workerpb.VerifyArchiveRequest
	group    uint
	copies   []uint
}

func (s *ReleaseDesk) archiveSource(ctx context.Context, actor, id uint) (retiredSource, error) {
	var a retiredSource
	var o model.OperationPlan
	db := s.db.WithContext(ctx)
	if id == 0 || actor == 0 || s.ArchiveAccess == nil || s.plane == nil || s.plane.Role != DevelopmentPlane || db.Where("id=? AND kind=? AND state=? AND owner_id=?", id, "retire", "detached", actor).Take(&o).Error != nil {
		return a, gitops.ErrForbidden
	}
	p, h, e := decodeOperation(&o)
	if e != nil || len(p.Members) != 1 || p.Members[0].ID != o.TargetID || h.GroupID == 0 || !s.ArchiveAccess(actor, h.GroupID, false) {
		return a, gitops.ErrForbidden
	}
	if db.Unscoped().First(&a.inst, o.TargetID).Error != nil || !a.inst.DeletedAt.Valid || stableWindowBinding(&a.inst) != p.Members[0].Binding || deskEnvironment(&a.inst) != "test" || a.inst.Status != model.InstanceStatusStopped {
		return a, ErrDeskBlocked
	}
	a.group = h.GroupID
	var b model.Backup
	if h.Backups[o.TargetID] == 0 || db.First(&a.snapshot, h.Backups[o.TargetID]).Error != nil || a.snapshot.InstanceID != o.TargetID || a.snapshot.RootBackupID == 0 || db.First(&b, a.snapshot.RootBackupID).Error != nil || b.InstanceID != o.TargetID || b.Status != model.BackupStatusCompleted || b.ParentID != nil || b.StorageID != nil || !validSum(b.Checksum) || b.Checksum != h.Verified[o.TargetID] {
		return a, ErrDeskBlocked
	}
	a.ref = &workerpb.VerifyArchiveRequest{InstanceUuid: a.inst.UUID, BackupUuid: b.UUID, Checksum: b.Checksum}
	a.copies, e = archiveCopies(db, o.ID, a.inst.NodeID)
	return a, e
}
func archiveCopies(db *gorm.DB, archive, origin uint) ([]uint, error) {
	copies := []uint{origin}
	var rows []model.ArchiveJob
	if db.Where("archive_id=? AND state=?", archive, "completed").Order("id").Find(&rows).Error != nil {
		return nil, ErrDeskBlocked
	}
	for _, row := range rows {
		switch row.Kind {
		case "copy":
			if !slices.Contains(copies, row.Destination) {
				copies = append(copies, row.Destination)
			}
		case "purge":
			copies = slices.DeleteFunc(copies, func(n uint) bool { return n == row.Source })
		}
	}
	return copies, nil
}
func (s *ReleaseDesk) ArchiveLocations(ctx context.Context, actor, id uint) ([]uint, error) {
	src, e := s.archiveSource(ctx, actor, id)
	return src.copies, e
}
func jobView(row model.ArchiveJob) ArchiveJobView {
	return ArchiveJobView{row, fmt.Sprintf("%s %d %s %d %d", strings.ToUpper(row.Kind), row.ArchiveID, row.Name, row.Source, row.Destination)}
}
func (s *ReleaseDesk) ArchiveJobs(ctx context.Context, actor uint) ([]ArchiveJobView, error) {
	var rows []model.ArchiveJob
	if s.ArchiveAccess == nil || actor == 0 {
		return nil, gitops.ErrForbidden
	}
	if e := s.db.WithContext(ctx).Where("owner_id=? OR state=?", actor, "review").Order("id DESC").Limit(100).Find(&rows).Error; e != nil {
		return nil, e
	}
	result := []ArchiveJobView{}
	for _, r := range rows {
		if s.ArchiveAccess(actor, r.GroupID, r.OwnerID != actor) {
			result = append(result, jobView(r))
		}
	}
	return result, nil
}

func (s *ReleaseDesk) archiveNode(ctx context.Context, id uint) (model.Node, workerpb.WorkerServiceClient, error) {
	var node model.Node
	n, ok := s.node.(*deskWorker)
	if !ok || id == 0 || s.db.WithContext(ctx).First(&node, id).Error != nil || node.Maintenance || node.Status != model.NodeStatusOnline || node.LastHeartbeat == nil || time.Since(*node.LastHeartbeat) > 90*time.Second {
		return node, nil, ErrDeskBlocked
	}
	c, live := n.inst.pool.Get(node.UUID)
	if !live || c.Worker == nil {
		return node, nil, ErrDeskBlocked
	}
	return node, c.Worker, nil
}

func validateRebuild(i *model.Instance, name string) error {
	if !strings.HasPrefix(name, "test-") || !deskName.MatchString(name) || len(name) > 52 || name == i.Name || i.Role != model.InstanceRoleBackend || i.ServerPort <= 0 || i.ProcessType != model.ProcessTypeDaemon || i.Type != model.InstanceTypeMinecraftJava && !isBedrock(i) {
		return gitops.ErrInvalidRequest
	}
	spec, e := parseLaunchSpec(i.LaunchSpec)
	if e != nil || spec == nil || !slices.Contains([]string{"paper", "folia", "spigot", "purpur", "vanilla", "fabric", "forge", "neoforge", "quilt", "bedrock"}, spec.CoreKind) || !safeLaunchRelPath(spec.CoreJar) || len(spec.JvmArgs)+len(spec.ExtraArgs) != 0 {
		return ErrDeskBlocked
	}
	cmd, e := deriveStartCommand(spec)
	if e != nil || cmd != i.StartCommand {
		return ErrDeskBlocked
	}
	return nil
}

func (s *ReleaseDesk) prepareArchive(ctx context.Context, actor uint, in ArchiveInput) (model.ArchiveJob, retiredSource, error) {
	r := model.ArchiveJob{OwnerID: actor, TokenID: in.TokenID, ArchiveID: in.ArchiveID, Source: in.Source, Destination: in.Destination, Kind: in.Kind, JDKID: in.JDKID, Reason: strings.TrimSpace(in.Reason), State: "review", Revision: 1}
	src, e := s.archiveSource(ctx, actor, r.ArchiveID)
	if e != nil {
		return r, src, e
	}
	r.GroupID = src.group
	if !slices.Contains(src.copies, in.Source) || len([]rune(r.Reason)) < 4 || len(r.Reason) > 160 || !deskNameReason(r.Reason) {
		return r, src, gitops.ErrInvalidRequest
	}
	source, _, e := s.archiveNode(ctx, r.Source)
	if e != nil {
		return r, src, e
	}
	dest, _, e := s.archiveNode(ctx, r.Destination)
	if e != nil {
		return r, src, e
	}
	r.Name = src.inst.Name
	var jdk model.NodeJDK
	switch r.Kind {
	case "copy":
		if r.Source == r.Destination || slices.Contains(src.copies, r.Destination) || in.JDKID != 0 || in.Name != "" {
			return r, src, gitops.ErrInvalidRequest
		}
	case "verify", "purge":
		if r.Source != r.Destination || in.JDKID != 0 || in.Name != "" || r.Kind == "purge" && r.TokenID != 0 {
			return r, src, gitops.ErrInvalidRequest
		}
	case "rebuild":
		if r.Source != r.Destination || validateRebuild(&src.inst, in.Name) != nil {
			return r, src, ErrDeskBlocked
		}
		r.Name = in.Name
		if src.inst.Type == model.InstanceTypeMinecraftJava {
			if in.JDKID == 0 || s.db.Where("id=? AND node_id=?", in.JDKID, dest.ID).Take(&jdk).Error != nil {
				return r, src, ErrDeskBlocked
			}
		} else if in.JDKID != 0 || dest.OS != "linux" || dest.Arch != "amd64" {
			return r, src, ErrDeskBlocked
		}
		var count int64
		if s.db.WithContext(ctx).Model(&model.Instance{}).Where("name=? OR (node_id=? AND server_port=?)", r.Name, r.Destination, src.inst.ServerPort).Count(&count).Error != nil || count != 0 {
			return r, src, ErrDeskBlocked
		}
	default:
		return r, src, gitops.ErrInvalidRequest
	}
	r.Digest = deskDigest([]any{r.ArchiveID, r.Source, r.Destination, r.OwnerID, r.TokenID, r.GroupID, r.Kind, r.Reason, r.Name, r.JDKID, jdk.Path, source.UUID, dest.UUID, src.ref.Checksum, src.inst.LaunchSpec, src.inst.ServerPort, src.copies})
	return r, src, nil
}
func (s *ReleaseDesk) PlanArchive(ctx context.Context, actor uint, in ArchiveInput, save bool) (ArchiveJobView, error) {
	r, _, e := s.prepareArchive(ctx, actor, in)
	if e != nil {
		return ArchiveJobView{}, e
	}
	if save {
		if r.Digest != in.Digest {
			return ArchiveJobView{}, gitops.ErrInputChanged
		}
		e = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var parent model.OperationPlan
			if tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&parent, r.ArchiveID).Error != nil || parent.State != "detached" {
				return ErrDeskBlocked
			}
			var outstanding int64
			if tx.Model(&model.ArchiveJob{}).Where("archive_id=? AND state IN ?", r.ArchiveID, []string{"review", "approved", "running", "interrupted"}).Count(&outstanding).Error != nil || outstanding > 0 {
				return ErrDeskBlocked
			}
			return tx.Create(&r).Error
		})
	}
	return jobView(r), e
}

func (s *ReleaseDesk) ActArchive(ctx context.Context, actor, id uint, action string, in ArchiveInput) (ArchiveJobView, error) {
	var r model.ArchiveJob
	empty := ArchiveJobView{}
	if id == 0 || actor == 0 || s.ArchiveAccess == nil || s.db.WithContext(ctx).First(&r, id).Error != nil {
		return empty, gitops.ErrForbidden
	}
	if r.Digest != in.Digest || r.Revision != in.Revision || in.Confirmation != jobView(r).Confirmation {
		return empty, gitops.ErrRevisionConflict
	}
	if !s.ArchiveAccess(r.OwnerID, r.GroupID, false) {
		return empty, gitops.ErrForbidden
	}
	next := ""
	switch action {
	case "reconcile":
		if actor != r.OwnerID || r.State != "interrupted" || !in.Acknowledge {
			return empty, gitops.ErrForbidden
		}
		return s.reconcileArchive(ctx, r)
	case "cancel":
		if actor != r.OwnerID || !slices.Contains([]string{"review", "approved"}, r.State) {
			return empty, gitops.ErrForbidden
		}
		next = "cancelled"
	case "approve", "reject":
		if actor == r.OwnerID || r.State != "review" || !s.ArchiveAccess(actor, r.GroupID, true) {
			return empty, gitops.ErrForbidden
		}
		next = "rejected"
		if action == "approve" {
			next = "approved"
			r.ReviewerID = actor
		}
	case "execute":
		if actor != r.OwnerID || r.State != "approved" || r.ReviewerID == actor || r.ReviewerID == 0 || !s.ArchiveAccess(r.ReviewerID, r.GroupID, true) || !in.Acknowledge {
			return empty, gitops.ErrForbidden
		}
		next = "running"
	default:
		return empty, gitops.ErrInvalidRequest
	}
	var src retiredSource
	if next == "approved" || next == "running" {
		if time.Since(r.CreatedAt) > time.Hour {
			return empty, gitops.ErrApprovalStale
		}
		if r.TokenID > 0 {
			var t model.AgentToken
			if s.AgentWriteAllowed == nil || !s.AgentWriteAllowed(r.OwnerID, r.TokenID, "test", "archive_request") || s.db.First(&t, r.TokenID).Error != nil || t.Revoked || !time.Now().Before(t.ExpiresAt) {
				return empty, gitops.ErrForbidden
			}
		}
		name := ""
		if r.Kind == "rebuild" {
			name = r.Name
		}
		current, a, e := s.prepareArchive(ctx, r.OwnerID, ArchiveInput{ArchiveID: r.ArchiveID, TokenID: r.TokenID, Source: r.Source, Destination: r.Destination, JDKID: r.JDKID, Name: name, Kind: r.Kind, Reason: r.Reason})
		if e != nil || current.Digest != r.Digest {
			return empty, gitops.ErrInputChanged
		}
		src = a
	}
	result := s.db.WithContext(ctx).Model(&model.ArchiveJob{}).Where("id=? AND state=? AND revision=?", id, r.State, r.Revision).Updates(map[string]any{"state": next, "revision": r.Revision + 1, "reviewer_id": r.ReviewerID})
	if result.Error != nil || result.RowsAffected != 1 {
		return empty, gitops.ErrRevisionConflict
	}
	r.Revision++
	r.State = next
	if next != "running" {
		return jobView(r), nil
	}
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Minute)
	defer cancel()
	e := s.executeArchive(run, &r, src)
	r.State = archiveResult(e)
	result = s.db.Model(&model.ArchiveJob{}).Where("id=? AND state=? AND revision=?", r.ID, "running", r.Revision).Updates(map[string]any{"state": r.State, "files": r.Files, "revision": r.Revision + 1, "instance_id": r.InstanceID})
	if result.Error != nil || result.RowsAffected != 1 {
		return empty, gitops.ErrRevisionConflict
	}
	r.Revision++
	if e != nil {
		return empty, ErrDeskBlocked
	}
	return jobView(r), nil
}

var errArchiveOutcomeUnknown = errors.New("archive mutation needs reconciliation")

func archiveResult(e error) string {
	if e == nil {
		return "completed"
	}
	if errors.Is(e, errArchiveOutcomeUnknown) {
		return "interrupted"
	}
	return "failed"
}

// A lost response cannot distinguish a failed write from a committed one.
// The next human action must be verification, never a second mutation.
func archiveMutationReceipt(kind string, receipt *workerpb.VerifyArchiveResponse, e error) error {
	if e != nil || !receipt.GetVerified() || kind == "copy" && receipt.GetRestoredFiles() < 1 {
		return errArchiveOutcomeUnknown
	}
	return nil
}
func reconcileReplica(kind string, proof *workerpb.VerifyArchiveResponse) (string, int64, error) {
	if proof == nil || proof.Absent == proof.Verified || proof.Verified && proof.RestoredFiles <= 0 {
		return "", 0, ErrDeskBlocked
	}
	if kind == "purge" && proof.Absent {
		return "completed", 0, nil
	}
	if kind != "purge" && proof.Verified {
		return "completed", proof.RestoredFiles, nil
	}
	return "failed", 0, nil
}

func relayArchive(ctx context.Context, src, dst workerpb.WorkerServiceClient, ref *workerpb.VerifyArchiveRequest) (*workerpb.VerifyArchiveResponse, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	from, e := src.ReadRetiredArchive(ctx, ref)
	if e != nil {
		return nil, e
	}
	to, e := dst.StoreRetiredArchive(ctx)
	if e != nil {
		return nil, e
	}
	var offset uint64
	for {
		data, e := from.Recv()
		if e == io.EOF {
			break
		}
		if e != nil || data == nil || data.Offset != offset || len(data.Data) == 0 || len(data.Data) > 256<<10 {
			return nil, ErrDeskBlocked
		}
		// A remote Worker cannot select the destination backup ID.
		if e = to.Send(&workerpb.RetiredChunk{Archive: ref, Offset: offset, Data: data.Data}); e != nil {
			return nil, e
		}
		offset += uint64(len(data.Data))
	}
	if offset == 0 {
		return nil, ErrDeskBlocked
	}
	return to.CloseAndRecv()
}

func (s *ReleaseDesk) executeArchive(ctx context.Context, r *model.ArchiveJob, a retiredSource) error {
	_, from, e := s.archiveNode(ctx, r.Source)
	if e != nil {
		return e
	}
	_, to, e := s.archiveNode(ctx, r.Destination)
	if e != nil {
		return e
	}
	var receipt *workerpb.VerifyArchiveResponse
	switch r.Kind {
	case "copy":
		receipt, e = relayArchive(ctx, from, to, a.ref)
		if err := archiveMutationReceipt(r.Kind, receipt, e); err != nil {
			return err
		}
	case "verify":
		receipt, e = from.VerifyArchive(ctx, a.ref)
	case "purge":
		receipt, e = from.PurgeRetiredArchive(ctx, a.ref)
		return archiveMutationReceipt(r.Kind, receipt, e)
	case "rebuild":
		n, ok := s.node.(*deskWorker)
		if !ok {
			return ErrDeskBlocked
		}
		original := a.inst
		rel := allocWorkDirRel(r.Name)
		i, err := n.inst.CreateManual(CreateInstanceRequest{GroupID: r.GroupID, NodeID: r.Destination, Name: r.Name, Kind: original.Kind, Role: original.Role, Type: original.Type, ProcessType: model.ProcessTypeDaemon, JDKID: r.JDKID, ServerPort: original.ServerPort, LaunchSpec: original.LaunchSpec, importWorkDir: rel, importPending: true})
		if err != nil {
			return err
		}
		r.InstanceID = i.ID
		imp := &ImportServerService{db: s.db, instance: n.inst}
		complete := false
		defer func() {
			if !complete {
				imp.failMigration(i.ID)
			}
		}()
		result := s.db.Model(&model.ArchiveJob{}).Where("id=? AND state=?", r.ID, "running").Update("instance_id", i.ID)
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrDeskBlocked
		}
		receipt, e = to.RebuildRetiredArchive(ctx, &workerpb.RebuildRetiredRequest{Archive: a.ref, Slug: rel[strings.LastIndex(rel, "/")+1:]})
		if e != nil || !receipt.GetVerified() || receipt.RestoredFiles <= 0 {
			return ErrDeskBlocked
		}
		// Preserve only the verified environment and runtime family. No routes,
		// service credentials, group memberships or automatic starts are cloned.
		spec, _ := parseLaunchSpec(original.LaunchSpec)
		tags := fmt.Sprintf(`["env:test","namespace:test","environment:test","platform:%s"]`, spec.CoreKind)
		u := s.db.Model(&model.Instance{}).Where("id=? AND import_state=? AND status=?", i.ID, model.ImportStatePending, model.InstanceStatusStopped).Update("tags", tags)
		if u.Error != nil || u.RowsAffected != 1 {
			return ErrDeskBlocked
		}
		if e = imp.finishMigration(i.ID); e != nil {
			return e
		}
		complete = true
	default:
		return ErrDeskBlocked
	}
	if e != nil || !receipt.GetVerified() || receipt.RestoredFiles < 1 {
		return ErrDeskBlocked
	}
	r.Files = receipt.RestoredFiles
	return nil
}

// An interrupted operation is never executed again automatically. The
// owner's explicit reconciliation reads the destination receipt only.
func (s *ReleaseDesk) reconcileArchive(ctx context.Context, r model.ArchiveJob) (ArchiveJobView, error) {
	empty := ArchiveJobView{}
	a, e := s.archiveSource(ctx, r.OwnerID, r.ArchiveID)
	if e != nil {
		return empty, e
	}
	_, client, e := s.archiveNode(ctx, r.Destination)
	if e != nil {
		return empty, e
	}
	next := "failed"
	switch r.Kind {
	case "rebuild":
		if r.InstanceID != 0 {
			var i model.Instance
			if e := s.db.WithContext(ctx).First(&i, r.InstanceID).Error; e == nil {
				if i.NodeID != r.Destination || i.Name != r.Name || i.ImportState == model.ImportStatePending {
					return empty, ErrDeskBlocked
				}
				if i.ImportState == "" {
					next = "completed"
				}
			} else if e != gorm.ErrRecordNotFound {
				return empty, e
			}
		}
	case "verify", "copy", "purge":
		proof, e := client.VerifyArchive(ctx, a.ref)
		if e != nil || proof == nil {
			return empty, ErrDeskBlocked
		}
		next, r.Files, e = reconcileReplica(r.Kind, proof)
		if e != nil {
			return empty, e
		}
	default:
		return empty, gitops.ErrInvalidRequest
	}
	result := s.db.WithContext(ctx).Model(&model.ArchiveJob{}).Where("id=? AND state=? AND revision=?", r.ID, "interrupted", r.Revision).Updates(map[string]any{"state": next, "files": r.Files, "revision": r.Revision + 1})
	if result.Error != nil || result.RowsAffected != 1 {
		return empty, gitops.ErrRevisionConflict
	}
	r.State = next
	r.Revision++
	return jobView(r), nil
}

func nodeHasRetiredData(tx *gorm.DB, id uint) bool {
	var rows []model.OperationPlan
	if tx.Where("kind=? AND state=?", "retire", "detached").Find(&rows).Error != nil {
		return true
	}
	for _, o := range rows {
		scope, _, e := decodeOperation(&o)
		if e != nil || len(scope.Members) != 1 {
			return true
		}
		copies, e := archiveCopies(tx, o.ID, scope.Members[0].NodeID)
		if e != nil || slices.Contains(copies, id) {
			return true
		}
	}
	return false
}

func retiredSnapshotHeld(tx *gorm.DB, snap *model.InstanceSnapshot) bool {
	if !tx.Migrator().HasTable(&model.OperationPlan{}) {
		return false
	}
	if opHold(tx, snap.InstanceID) {
		return true
	}
	var rows []model.OperationPlan
	if e := tx.Where("target_id=? AND kind=? AND state IN ?", snap.InstanceID, "retire", []string{"archived", "detached"}).Find(&rows).Error; e != nil {
		return true
	}
	for _, o := range rows {
		p, h, e := decodeOperation(&o)
		if e != nil || len(p.Members) != 1 {
			return true
		}
		if h.Backups[o.TargetID] != snap.ID {
			continue
		}
		copies, e := archiveCopies(tx, o.ID, p.Members[0].NodeID)
		if e != nil || len(copies) > 0 {
			return true
		}
	}
	return false
}
func retiredBackupHeld(tx *gorm.DB, id uint) bool {
	if !tx.Migrator().HasTable(&model.OperationPlan{}) {
		return false
	}
	var rows []model.InstanceSnapshot
	if tx.Where("root_backup_id=?", id).Find(&rows).Error != nil {
		return true
	}
	for j := range rows {
		if retiredSnapshotHeld(tx, &rows[j]) {
			return true
		}
	}
	return false
}
