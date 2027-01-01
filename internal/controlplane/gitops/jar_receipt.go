package gitops

import (
	"encoding/json"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// VerifiedJarReceipt is a necessary check. The caller also validates the catalog
// and compares the config digest to the independently verified target receipt.
func VerifiedJarReceipt(b model.DeliveryBatch, target uint) bool {
	var r model.JarReceipt
	return target > 0 && b.State == model.DeliveryBatchSucceeded && json.Unmarshal([]byte(b.JarReceipt), &r) == nil &&
		r.State == "activated" && r.TargetID == target && manifestDigestPattern.MatchString(r.Generation) &&
		r.JarLockID == b.JarLockID && r.JarLockDigest == b.JarLockDigest &&
		manifestDigestPattern.MatchString(r.JarLockID) && manifestDigestPattern.MatchString(r.JarLockDigest) &&
		manifestDigestPattern.MatchString(r.ConfigDigest) && manifestDigestPattern.MatchString(r.SHA256) &&
		r.Plugin != "" && r.Version != "" && r.SHA256 == b.JarSHA256 && r.Plugin == b.JarPlugin && r.Version == b.JarVersion
}
