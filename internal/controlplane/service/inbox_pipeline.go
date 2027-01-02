package service

import (
	"encoding/json"
	"fmt"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
	"net/url"
	"slices"
	"strconv"
	"time"
)

type linkedRollback struct {
	Href        string
	FailureCode string
	CreatedAt   time.Time
	ApprovedAt  *time.Time
	owner       uint
	targets     []uint
	fallback    InboxItem
}

// Reuse the delivery service's frozen payload, including JAR and baseline fields.
// Listing the inbox must not claim a ticket or execute an operation.
func inboxDeliveryMatches(t model.ApprovalTicket, b model.DeliveryBatch, targets []uint) bool {
	return t.ApplicantKind == model.ApprovalApplicantHuman && t.ConsumedAt == nil &&
		b.PolicyDigest == deliveryPolicyDigest(b.ManifestID, targets, b.Mode) && verifyDeliveryPayload(&b, targets, &t) == nil
}

func inboxJarActivated(b model.DeliveryBatch, rows []model.DeliveryTarget) bool {
	if len(rows) != 1 || !gitops.VerifiedJarReceipt(b, rows[0].TargetID) {
		return false
	}
	var receipt model.JarReceipt
	return json.Unmarshal([]byte(b.JarReceipt), &receipt) == nil && receipt.ConfigDigest == rows[0].ExpectedDigest && receipt.ConfigDigest == rows[0].AppliedDigest
}

func (v *inboxView) rollbackItems(since time.Time) (map[uint]linkedRollback, error) {
	linked := map[uint]linkedRollback{}
	if !v.Access.Can("release.rollback") || !v.Access.Can("release.read") || !v.Access.Can("instance.read") {
		return linked, nil
	}
	q := v.db.Model(&model.RollbackOrder{})
	if v.ReviewRollback == nil {
		q = q.Where("created_by = ?", v.Access.UserID)
	}
	states := []string{"awaiting_approval", "approved", "running", "paused"}
	if v.history {
		q = q.Where("state IN ? OR updated_at >= ?", states, since)
	} else {
		q = q.Where("state IN ?", states)
	}
	var rows []model.RollbackOrder
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, o := range rows {
		var ids []uint
		if json.Unmarshal([]byte(o.TargetIDsJSON), &ids) != nil || len(ids) == 0 || !v.allowed(ids) {
			continue
		}
		mine := o.CreatedBy == v.Access.UserID
		canReview := (!mine || v.Auth.CanReviewOwnRelease(o.CreatedBy, ids)) && v.ReviewRollback != nil && v.ReviewRollback(v.Auth, o.CreatedBy, ids, o.HistoryDeliveryID != 0 || o.JarLockID != "" || o.JarLockDigest != "")
		if !mine && !canReview {
			continue
		}
		href := fmt.Sprintf("/gitops/rollback/%d?environment=%s", o.ID, url.QueryEscape(o.Environment))
		p := 3
		if o.State == "failed" {
			p = 2
		}
		if o.State == "awaiting_approval" && canReview || o.State == "paused" && o.FailureCode != "DELIVERY_APPROVAL_REQUIRED" && (mine || v.Access.UserID == o.ApprovedBy) {
			p = 1
		}
		item := InboxItem{Key: inboxKey("rollback", o.ID), Kind: "rollback", Label: "rollback", Priority: p, State: string(o.State), Mine: mine, Targets: ids, Started: o.CreatedAt, At: o.UpdatedAt, Running: o.State == "running", Href: href}
		if o.DeliveryID != 0 && v.Access.Can("release.read") {
			if _, exists := linked[o.DeliveryID]; !exists {
				linked[o.DeliveryID] = linkedRollback{href, o.FailureCode, o.CreatedAt, o.ApprovedAt, o.CreatedBy, ids, item}
				continue
			}
		}
		v.items = append(v.items, item)
	}
	return linked, nil
}

func (v *inboxView) releases() error {
	a := v.Access
	// 可能已经产生副作用的超时和重启回执需要人工核对。
	uncertain := map[uint]bool{}
	var receiptIDs []uint
	since := v.now.AddDate(0, 0, -7)
	if err := v.db.Model(&model.ApprovalReceipt{}).Where("outcome = ? AND finished_at >= ?", model.ApprovalReceiptUnverified, since).Pluck("ticket_id", &receiptIDs).Error; err != nil {
		return err
	}
	for _, id := range receiptIDs {
		uncertain[id] = true
	}
	var tickets []model.ApprovalTicket
	q := v.db.Select("id,action,target_type,target_id,status,applicant_user_id,applicant_kind,expires_at,created_at,updated_at,decided_at,decided_by_user_id,payload_hash,consumed_at,CASE WHEN target_type='delivery_batch' AND status='pending' THEN payload_frozen ELSE '' END AS payload_frozen")
	if !(a.Can("approval.read") || a.Can("approval.decide")) {
		q = q.Where("applicant_user_id = ?", a.UserID)
	}
	open := []string{"pending", "executing"}
	activeJobs := v.db.Model(&model.Task{}).Where("state IN ?", []string{"pending", "running"})
	q = q.Where("status IN ? OR updated_at >= ? OR id IN ? OR id IN (?)", open, since, receiptIDs,
		activeJobs.Session(&gorm.Session{}).Select("approval_id").Where("kind = ? AND approval_id > 0", model.TaskKindApprovalExecute))
	if err := q.Find(&tickets).Error; err != nil {
		return err
	}
	byID := map[uint]model.ApprovalTicket{}
	var linked []uint
	for _, t := range tickets {
		byID[t.ID] = t
		if t.TargetType == "delivery_batch" {
			linked = append(linked, t.ID)
		}
	}
	// Rollbacks are owned by the release service. Correlate only when the
	// source supplies a real batch identifier, never by matching titles or dates.
	rollbacks, err := v.rollbackItems(since)
	if err != nil {
		return err
	}
	var batches []model.DeliveryBatch
	q = v.db.Select("id,state,created_at,updated_at,approval_id,task_id,created_by,manifest_id,manifest_digest,policy_digest,verification,mode,jar_lock_id,jar_lock_digest,jar_plugin,jar_version,jar_sha256,jar_receipt,jar_baseline")
	states := []string{"pending", "approved", "preparing", "applying", "paused", "awaiting_approval"}
	q = q.Where("state IN ? OR approval_id IN ? OR updated_at >= ? OR task_id IN (?)", states, linked, since,
		activeJobs.Session(&gorm.Session{}).Select("task_id").Where("kind = ?", TaskKindGitOpsDelivery))
	if !a.Can("release.read") {
		q = q.Where("approval_id IN ?", linked)
	}
	if err := q.Find(&batches).Error; err != nil {
		return err
	}
	activeBatches := map[uint]bool{}
	var ids []uint
	for _, b := range batches {
		activeBatches[b.ID] = slices.Contains(states, string(b.State))
		ids = append(ids, b.ID)
	}
	targets := map[uint][]model.DeliveryTarget{}
	steps := map[uint][]model.DeliveryStep{}
	for len(ids) > 0 {
		n := min(len(ids), 400)
		var rows []model.DeliveryTarget
		if err := v.db.Select("id,batch_id,target_id,state,current_step,updated_at,expected_digest,applied_digest,last_error").Where("batch_id IN ?", ids[:n]).Order("id").Find(&rows).Error; err != nil {
			return err
		}
		ids = ids[n:]
		var tids []uint
		for _, r := range rows {
			targets[r.BatchID] = append(targets[r.BatchID], r)
			if v.full || activeBatches[r.BatchID] || r.State == model.DeliveryTargetStateActivated {
				tids = append(tids, r.ID)
			}
		}
		for len(tids) > 0 {
			m := min(400, len(tids))
			var list []model.DeliveryStep
			if err := v.db.Select("target_id,name,state,updated_at,receipt").Where("target_id IN ?", tids[:m]).Order("id").Find(&list).Error; err != nil {
				return err
			}
			for _, s := range list {
				steps[s.TargetID] = append(steps[s.TargetID], s)
			}
			tids = tids[m:]
		}
	}
	for _, b := range batches {
		var scope []uint
		for _, r := range targets[b.ID] {
			scope = append(scope, r.TargetID)
		}
		if len(scope) == 0 || !v.allowed(scope) {
			continue
		}
		var t model.ApprovalTicket
		if b.ApprovalID != nil {
			t = byID[*b.ApprovalID]
		}
		if t.ID != 0 && (t.TargetType != "delivery_batch" || t.TargetID != fmt.Sprint(b.ID) || t.ApplicantUserID != b.CreatedBy || t.Action != deliveryApprovalAction) {
			t = model.ApprovalTicket{}
		}
		mine := b.CreatedBy == a.UserID
		actionable := b.State == "awaiting_approval" && (!mine || v.Auth.CanReviewOwnDeliveryTargets(b.CreatedBy, scope)) && a.Can("approval.decide") && v.Review != nil && t.Status == "pending" && t.ExpiresAt.After(v.now) && inboxDeliveryMatches(t, b, scope) && v.Review(v.Auth, b.CreatedBy, scope, b.JarLockID != "" || b.JarLockDigest != "")
		if !a.Can("release.read") && !actionable && !mine {
			continue
		}
		if !mine && !a.IsPlatformAdmin && !actionable && (!a.Can("release.read") || t.DecidedByUserID == nil || *t.DecidedByUserID != a.UserID) {
			continue
		}
		it := InboxItem{Key: inboxKey("delivery", b.ID), Kind: "delivery", Label: "delivery", State: string(b.State), Priority: 3, Targets: scope, Mine: mine, Started: b.CreatedAt, At: b.UpdatedAt}
		if b.JarLockID != "" {
			it.Label = "combined"
		}
		if a.Can("release.read") {
			it.Href = fmt.Sprintf("/gitops/deliveries/%d", b.ID)
		}
		o, linkedOrder := rollbacks[b.ID]
		linkedOrder = linkedOrder && o.owner == b.CreatedBy && slices.Equal(o.targets, scope)
		if linkedOrder {
			delete(rollbacks, b.ID)
			it.Label = "rollback"
			it.Started = o.CreatedAt
			at := o.CreatedAt
			if o.ApprovedAt != nil {
				at = *o.ApprovedAt
			}
			it.Steps = append(it.Steps, InboxStep{"rollback", "accepted", at, o.Href, 0})
		}
		if t.ID != 0 {
			link := approvalLink(t.ID, mine)
			at, status := t.UpdatedAt, t.Status
			if t.DecidedAt != nil && (status == "succeeded" || status == "failed" || status == "executing") {
				at, status = *t.DecidedAt, "accepted"
			}
			it.Steps = append(it.Steps, InboxStep{"approval", status, at, link, 0})
			if t.UpdatedAt.After(it.At) {
				it.At = t.UpdatedAt
			}
			if job, ok := v.executions[t.ID]; ok && job.CreatedBy == t.ApplicantUserID {
				v.attachTask(&it, job, "approval_execute")
			}
			if actionable || it.Href == "" {
				it.Href = link
			}
			if t.Status == "pending" && t.ExpiresAt.After(v.now) {
				it.Expires = &t.ExpiresAt
			}
		}
		if it.Href == "" {
			continue
		}
		switch b.State {
		case "awaiting_approval":
			if actionable {
				it.Priority = 1
			}
			if t.Status == "pending" && !t.ExpiresAt.After(v.now) {
				it.State = "expired"
			}
			switch t.Status {
			case "rejected", "expired", "withdrawn", "failed":
				it.State, it.Priority = t.Status, 2
			case "pending", "executing":
			default:
				it.State, it.Priority = "unconfirmed", 1
			}
			if t.Status == "executing" {
				it.State = "approved"
				it.Running = true
			}
		case "paused":
			if mine || a.IsPlatformAdmin {
				it.Priority = 1
			}
		case "failed":
			it.Priority = 2
			for _, target := range targets[b.ID] {
				if target.LastError == "PAIRED_DELIVERY_UNCONFIRMED" {
					it.State, it.Priority = "unconfirmed", 1
					break
				}
			}
		case "cancelled":
			if t.Status == "rejected" || t.Status == "withdrawn" || t.Status == "expired" {
				it.State = t.Status
			}
		case "succeeded":
			it.State = "activated"
			for _, r := range targets[b.ID] {
				if r.State == "activated" && b.JarLockID == "" && !servingConfirmed(v.db, b, r) {
					it.State, it.Priority = "unconfirmed", 1
					break
				}
				if r.State != "activated" && r.State != "readback_ok" {
					it.State, it.Priority = "unconfirmed", 1
					break
				}
				if !validSum(r.ExpectedDigest) || r.ExpectedDigest != r.AppliedDigest || r.LastError != "" {
					it.State, it.Priority = "unconfirmed", 1
					break
				}
				if r.State != "activated" || r.CurrentStep != "" {
					it.State = "pending_restart"
					it.Priority = 2
				}
			}
		default:
			it.Running = true
		}
		job, found := v.jobs[b.TaskID]
		found = found && job.CreatedBy == b.CreatedBy && job.Kind == TaskKindGitOpsDelivery
		if found {
			v.attachTask(&it, job, "task")
		}
		if (b.State == "failed" || b.State == "cancelled") && found && !job.State.IsTerminal() {
			it.State, it.Priority = "unconfirmed", 1
		}
		if it.Running && it.State == "applying" {
			for _, target := range targets[b.ID] {
				if target.CurrentStep == "activate" {
					it.State = "activating"
					break
				}
			}
		}
		if b.State == "succeeded" {
			if (b.JarLockID != "" || b.JarLockDigest != "") && !inboxJarActivated(b, targets[b.ID]) {
				it.State, it.Priority = "unconfirmed", 1
			}
			missing := b.TaskID == "" || a.Can("task.read") && (mine || a.IsPlatformAdmin) && !found
			exec, hasExec := v.executions[t.ID]
			if missing || found && job.State != model.TaskStateSucceeded ||
				(b.ApprovalID != nil && (t.ID != 0 || mine || a.Can("approval.read") || a.Can("approval.decide")) && t.Status != "succeeded") ||
				(t.ID != 0 && hasExec && exec.CreatedBy == b.CreatedBy && exec.State != model.TaskStateSucceeded) {
				it.State, it.Priority = "unconfirmed", 1
			}
		}
		// 没有任务读取权限时只看核验结论。校验关联任务的终态不会授予任务详情、跳转或通知访问权。
		if !found && (b.Verification != nil || b.JarLockID != "") && a.Can("release.read") {
			var linked model.Task
			if err := v.db.Select("state").Where("task_id=? AND kind=? AND created_by=? AND detail=?", b.TaskID, TaskKindGitOpsDelivery, b.CreatedBy, b.ManifestID).Take(&linked).Error; err == nil {
				found = true
				job.State = linked.State
			}
		}
		if it.State == "activated" && b.JarLockID != "" && (!a.Can("release.read") || !found || job.State != model.TaskStateSucceeded) {
			it.State, it.Priority = "unconfirmed", 1
		}
		if a.Can("release.read") && v.acceptVerification(b, targets[b.ID], job, found, it.State) {
			receipt := b.Verification
			it.State = receipt.Kind
			it.Priority = 3
			if v.full {
				it.MaxPlayers = receipt.ObservedMax
				it.RuntimePlatform = receipt.Platform
				it.MOTDVerified = receipt.MOTDVerified
				it.Steps = append(it.Steps, InboxStep{receipt.Kind, "succeeded", receipt.CheckedAt, it.Href, 0})
			}
			if receipt.CheckedAt.After(it.At) {
				it.At = receipt.CheckedAt
			}
		}
		if it.Running && (found && job.State.IsTerminal() || t.Status == "failed" || t.Status == "rejected" || t.Status == "withdrawn" || t.Status == "expired") {
			it.State, it.Priority, it.Running = "unconfirmed", 1, false
		}
		done, total := 0, 0
		for _, r := range targets[b.ID] {
			if r.UpdatedAt.After(it.At) {
				it.At = r.UpdatedAt
			}
			for _, s := range steps[r.ID] {
				if !slices.Contains([]string{"prepare", "apply", "readback", "activate"}, s.Name) {
					continue
				}
				total++
				if s.State == "succeeded" || s.State == "skipped" {
					done++
				}
				if s.UpdatedAt.After(it.At) {
					it.At = s.UpdatedAt
				}
				if !v.full {
					continue
				}
				state := string(s.State)
				if (s.State == "pending" || s.State == "skipped" && b.State == "cancelled") && (b.State == "failed" || b.State == "cancelled") {
					state = "not_started"
				}
				at := s.UpdatedAt
				// 暂停或失败的旧批次也可能保留成功的磁盘步骤，不能据此推断运行状态。
				if s.Name == "activate" && s.State == model.DeliveryStepSucceeded && b.State != model.DeliveryBatchSucceeded && b.JarLockID == "" {
					state = "unconfirmed"
				}
				if s.Name == "activate" && (it.State == historicalReadback || it.State == deliverySuperseded) {
					state = "skipped"
				}
				if s.Name == "activate" && it.State == "activated" && s.State == model.DeliveryStepSkipped {
					state = "succeeded"
				}
				if s.Name == "activate" && it.State == runtimeVerified {
					state = "succeeded"
					at = b.Verification.CheckedAt
				}
				it.Steps = append(it.Steps, InboxStep{s.Name, state, at, "", r.TargetID})
			}
		}
		if uncertain[t.ID] {
			it.State, it.Priority, it.Running = "unconfirmed", 1, false
		}
		if linkedOrder && o.FailureCode == "DELIVERY_NOT_STARTED" && b.State == model.DeliveryBatchPending {
			it.State, it.Running, it.Href, it.Priority = "paused", false, o.Href, o.fallback.Priority
		}
		if linkedOrder && (o.FailureCode == "RECEIPT_UNCONFIRMED" || o.FailureCode == "DELIVERY_INTERRUPTED") {
			it.Priority = 1
			it.State = "unconfirmed"
			it.Running = false
			it.Href = o.Href
			for _, id := range scope {
				if v.env[id] == "prod" {
					it.Priority = 0
				}
			}
		}
		if v.full && a.Can("release.read") && it.State == "activated" && b.JarLockID != "" && inboxJarActivated(b, targets[b.ID]) {
			var jar model.JarReceipt
			if json.Unmarshal([]byte(b.JarReceipt), &jar) == nil && jar.Runtime != nil && safeRuntimePluginField(jar.Plugin) && safeRuntimePluginField(jar.Version) {
				it.RuntimePlatform = jar.Runtime.Platform
				it.RuntimePlugin = jar.Runtime.Plugin
				it.RuntimeVersion = jar.Runtime.Version
				it.MaxPlayers = int(jar.Runtime.ObservedMax)
				it.MOTDVerified = jar.Runtime.MOTDVerified
			}
		}
		if it.State == "unconfirmed" {
			it.MaxPlayers, it.RuntimePlatform, it.MOTDVerified = 0, "", false
			for i := range it.Steps {
				if it.Steps[i].Label == "activate" && it.Steps[i].State == "succeeded" {
					it.Steps[i].State = "unconfirmed"
				}
			}
		}
		if it.Running && total > 0 {
			pc := done * 100 / total
			it.Progress = &pc
		}
		v.items = append(v.items, it)
	}
	for _, o := range rollbacks {
		v.items = append(v.items, o.fallback)
	}
	for _, t := range tickets {
		if t.TargetType == "delivery_batch" {
			continue
		}
		mine := t.ApplicantUserID == a.UserID
		var ids []uint
		if t.TargetType == "instance" {
			id, err := strconv.ParseUint(t.TargetID, 10, 32)
			if err != nil || !v.allowed([]uint{uint(id)}) {
				continue
			}
			ids = []uint{uint(id)}
		} else if !mine && !a.IsPlatformAdmin || a.TokenScopedInstanceIDs != nil || a.TokenScopedNodeIDs != nil {
			continue
		}
		pending := t.Status == "pending" && t.ExpiresAt.After(v.now)
		if !mine && !(a.Can("approval.decide") && pending && (v.Supports == nil || v.Supports(t.Action))) && !(t.DecidedByUserID != nil && *t.DecidedByUserID == a.UserID) {
			continue
		}
		p := 3
		if pending && !mine && (v.Supports == nil || v.Supports(t.Action)) {
			p = 1
		}
		state := t.Status
		if !pending && state == "pending" {
			state = "expired"
		}
		if state == "failed" || state == "rejected" || state == "expired" {
			p = 2
		}
		it := InboxItem{Key: inboxKey("approval", t.ID), Kind: "approval", Label: "approval", State: state, Targets: ids, Mine: mine, Running: t.Status == "executing", Priority: p, At: t.UpdatedAt, Started: t.CreatedAt, Href: approvalLink(t.ID, mine)}
		if pending {
			it.Expires = &t.ExpiresAt
		}
		if job, ok := v.executions[t.ID]; ok && job.CreatedBy == t.ApplicantUserID {
			v.attachTask(&it, job, "approval_execute")
			if t.Status == "succeeded" && job.State != model.TaskStateSucceeded || t.Status == "executing" && job.State.IsTerminal() {
				it.State, it.Priority, it.Running = "unconfirmed", 1, false
			}
		}
		if uncertain[t.ID] {
			it.State, it.Priority, it.Running = "unconfirmed", 1, false
		}
		if t.ApplicantKind == "agent" {
			it.Label = "agent"
		}
		v.items = append(v.items, it)
	}
	return nil
}
func approvalLink(id uint, mine bool) string {
	view := "all"
	if mine {
		view = "mine"
	}
	return fmt.Sprintf("/approvals?view=%s&ticket=%d", view, id)
}
func (v *inboxView) rolling() error {
	a := v.Access
	if !a.Can("instance.read") {
		return nil
	}
	since := v.now.AddDate(0, 0, -7)
	var ops []model.InstanceRollingOp
	q := v.db.Select("id,targets_json,created_by,state,cursor,requested,failed,created_at,updated_at")
	if !a.IsPlatformAdmin {
		q = q.Where("created_by = ?", a.UserID)
	}
	if v.history {
		q = q.Where("state IN ? OR updated_at >= ?", []string{"pending", "running", "paused"}, since)
	} else {
		q = q.Where("state IN ?", []string{"pending", "running", "paused"})
	}
	if err := q.Find(&ops).Error; err != nil {
		return err
	}
	for _, o := range ops {
		if json.Unmarshal([]byte(o.TargetsJSON), &o.Targets) != nil || len(o.Targets) == 0 || !v.allowed(o.Targets) {
			continue
		}
		state, p := string(o.State), 3
		if o.State == "paused" {
			p = 1
		} else if o.Failed > 0 {
			p = 2
			if o.State == "done" {
				state = "failed"
			}
		}
		pc := min(100, max(0, o.Cursor*100/max(1, o.Requested)))
		v.items = append(v.items, InboxItem{Key: inboxKey("rolling", o.ID), Label: "rolling", Kind: "rolling", State: state, Mine: o.CreatedBy == a.UserID, Targets: o.Targets, Running: o.State == "pending" || o.State == "running", Progress: &pc, Priority: p, At: o.UpdatedAt, Started: o.CreatedAt, Href: "/instances"})
	}
	var orders []model.ConfigDeliveryOrder
	q = v.db.Select("id,status,created_by,created_at,updated_at")
	if !a.IsPlatformAdmin {
		q = q.Where("created_by = ?", a.UserID)
	}
	active := []string{"rolling", "rolling_back", "observing", "paused", "pending_approval", "approved"}
	if v.history {
		q = q.Where("status IN ? OR updated_at >= ?", active, since)
	} else {
		q = q.Where("status IN ?", active)
	}
	if err := q.Find(&orders).Error; err != nil {
		return err
	}
	if len(orders) == 0 {
		return nil
	}
	var ids []uint
	for _, r := range orders {
		ids = append(ids, r.ID)
	}
	var rows []model.ConfigDeliveryTarget
	if err := v.db.Select("instance_id,order_id,status").Where("order_id IN ?", ids).Find(&rows).Error; err != nil {
		return err
	}
	targets := map[uint][]uint{}
	for _, r := range rows {
		targets[r.OrderID] = append(targets[r.OrderID], r.InstanceID)
	}
	for _, o := range orders {
		ids := targets[o.ID]
		if len(ids) == 0 || !v.allowed(ids) {
			continue
		}
		p := 3
		if o.Status == "paused" {
			p = 1
		} else if o.Status == "failed" {
			p = 2
		}
		v.items = append(v.items, InboxItem{Key: inboxKey("config", o.ID), Kind: "config", Label: "config", State: string(o.Status), Mine: o.CreatedBy == a.UserID, Priority: p, Running: slices.Contains([]string{"rolling", "rolling_back", "observing", "approved"}, string(o.Status)), Targets: ids, At: o.UpdatedAt, Started: o.CreatedAt, Href: fmt.Sprintf("/config-deliveries/%d", o.ID)})
	}
	return nil
}

// 不能由一份回执掩盖其它类型的异常。任务、批次和目标仍须属于同一操作。
func (v *inboxView) acceptVerification(b model.DeliveryBatch, targets []model.DeliveryTarget, job model.Task, found bool, state string) bool {
	proof := b.Verification
	if proof == nil || b.State != model.DeliveryBatchSucceeded || b.JarLockID != "" || b.JarLockDigest != "" || !validSum(b.ManifestDigest) ||
		proof.ManifestDigest != b.ManifestDigest || len(targets) == 0 || proof.TargetCount != len(targets) || proof.FileCount < len(targets) || proof.CheckedAt.IsZero() {
		return false
	}
	for _, evidence := range proof.EvidenceBatches {
		if evidence <= b.ID {
			return false
		}
	}
	switch proof.Kind {
	case historicalReadback:
		if b.ApprovalID != nil || len(proof.EvidenceBatches) == 0 || b.Mode != "auto" || !found || job.State != model.TaskStateCanceled {
			return false
		}
		for _, target := range targets {
			if !validSum(target.ExpectedDigest) || !validSum(target.AppliedDigest) || target.State != model.DeliveryTargetStateActivated || target.CurrentStep != "" || target.LastError != "" {
				return false
			}
		}
		return state == "unconfirmed"
	case runtimeVerified, deliverySuperseded:
		if state != "pending_restart" || len(targets) != 1 || targets[0].State != model.DeliveryTargetStateReadbackOK || targets[0].CurrentStep != "" || (proof.FileCount != 1 && (proof.FileCount > 3 || proof.Kind != runtimeVerified || (proof.Platform != "paper" && proof.Platform != "folia"))) || !found || job.State != model.TaskStateSucceeded {
			return false
		}
		if proof.Kind == deliverySuperseded {
			return validSum(proof.Generation) && len(proof.EvidenceBatches) <= 1
		}
		if proof.Platform != "paper" && proof.Platform != "folia" && (proof.MOTDVerified || proof.Platform != "" && proof.Platform != "velocity") {
			return false
		}
		return validSum(proof.Generation) && proof.ProcessStartedAt != nil && proof.ProcessStartedAt.After(b.UpdatedAt) && proof.ProcessStartedAt.Before(proof.CheckedAt) && proof.ObservedMax > 0
	}
	return false
}
