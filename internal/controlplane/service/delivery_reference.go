package service

import (
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
)

// 只保留可证明等价的现有附属文件。正文永远不做替换，也不允许带引用的文件进入写队列。
type preservedFile struct {
	actual, semantic string
}

func preserveReference(path string, live, desired []byte, actual string) (preservedFile, error) {
	if !gitopsconfig.BackendCompanion(path) || !gitopsconfig.ValueReference.Match(desired) || gitops.ManifestDigest(live) != actual || !sameConfig(path, live, desired) {
		return preservedFile{}, ErrDeliveryManifestChanged
	}
	return preservedFile{actual, gitopsconfig.SemanticDigest(path, string(desired))}, nil
}

func (p preservedFile) expected(digest string) string {
	if p.actual != "" {
		return p.actual
	}
	return digest
}

// 聚合摘要标识清单。逐文件事件单独记录实读字节，不能拿语义一致冒充逐字节相等。
func (p preservedFile) readback(id uint, path, sum, expected string, written bool) map[string]any {
	fields := map[string]any{"instanceId": id, "path": path, "digest": sum, "written": written}
	if p.actual != "" {
		fields["expectedDigest"] = expected
		fields["semanticDigest"] = p.semantic
	}
	return fields
}
