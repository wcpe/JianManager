package gitops

import (
	"encoding/json"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"time"
)

// VerifiedJarReceipt is a necessary check. The caller also validates the catalog
// and compares the config digest to the independently verified target receipt.
func VerifiedJarReceipt(b model.DeliveryBatch, target uint) bool {
	var r model.JarReceipt
	return target > 0 && b.State == model.DeliveryBatchSucceeded && json.Unmarshal([]byte(b.JarReceipt), &r) == nil &&
		validRuntimeEvidence(b, r) && r.State == "activated" && r.TargetID == target && manifestDigestPattern.MatchString(r.Generation) &&
		r.JarLockID == b.JarLockID && r.JarLockDigest == b.JarLockDigest &&
		manifestDigestPattern.MatchString(r.JarLockID) && manifestDigestPattern.MatchString(r.JarLockDigest) &&
		manifestDigestPattern.MatchString(r.ConfigDigest) && manifestDigestPattern.MatchString(r.SHA256) &&
		r.Plugin != "" && r.Version != "" && r.SHA256 == b.JarSHA256 && r.Plugin == b.JarPlugin && r.Version == b.JarVersion
}

// 以审批冻结的计划区分早期代理批次和必须携带运行观测的新批次。
func validRuntimeEvidence(b model.DeliveryBatch, r model.JarReceipt) bool {
	var baseline struct {
		Plan struct {
			Platform, Plugin, Version, SHA256 string
			TargetID                          uint
			Settings                          gitopsconfig.BackendSettings
		}
		Process struct{ Generation string }
	}
	if b.JarBaseline == "" || json.Unmarshal([]byte(b.JarBaseline), &baseline) != nil {
		return false
	}
	p := baseline.Plan
	if p.TargetID != r.TargetID || p.Plugin != r.Plugin || p.Version != r.Version || p.SHA256 != r.SHA256 || !manifestDigestPattern.MatchString(baseline.Process.Generation) || baseline.Process.Generation == r.Generation {
		return false
	}
	if p.Platform == "" {
		return r.Runtime == nil
	}
	e := r.Runtime
	if !e.Matches(r.Plugin, r.Version) || e.Platform != p.Platform || e.CheckedAt.Before(b.CreatedAt) || e.CheckedAt.After(b.UpdatedAt.Add(time.Second)) {
		return false
	}
	if p.Platform == "velocity" {
		return true
	}
	return e.ProcessStartedAt != nil && e.ProcessStartedAt.After(b.CreatedAt) && e.ObservedMax == p.Settings.Max && e.MOTDVerified == (p.Settings.MOTD != "") &&
		manifestDigestPattern.MatchString(p.Settings.Semantic) && (p.Settings.MOTD == "" || manifestDigestPattern.MatchString(p.Settings.MOTD))
}
