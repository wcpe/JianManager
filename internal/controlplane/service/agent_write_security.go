package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// ErrCASConflict 表示配置/文件写入的基线版本或内容摘要已经变化，失败路径必须零副作用。
var ErrCASConflict = errors.New("CAS_CONFLICT: 基线已变化")

// CASBaseline 是 MCP 写入请求携带的可选基线条件；至少提供一个可比较条件。
type CASBaseline struct {
	ExpectedRevision *uint
	ExpectedSHA256   string
}

var agentPathWriteLocks sync.Map

// withAgentPathLock 串行化同一实例同一路径的内容写入；锁只覆盖短路径，不发送 Worker RPC。
func withAgentPathLock(instanceID uint, path string, fn func() error) error {
	key := fmt.Sprintf("%d:%s", instanceID, strings.TrimSpace(path))
	value, _ := agentPathWriteLocks.LoadOrStore(key, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	return fn()
}

func (b CASBaseline) valid() bool {
	return (b.ExpectedRevision != nil) || strings.TrimSpace(b.ExpectedSHA256) != ""
}

func sha256HexText(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func compareCASBaseline(b CASBaseline, revision uint, currentHash string, hasCurrent bool) error {
	if !b.valid() {
		return fmt.Errorf("%w: 写入必须提供 expectedRevision 或 expectedSha256", ErrCASConflict)
	}
	if b.ExpectedRevision != nil {
		if *b.ExpectedRevision == 0 && hasCurrent && strings.TrimSpace(b.ExpectedSHA256) == "" {
			return ErrCASConflict
		}
		if *b.ExpectedRevision != revision {
			return ErrCASConflict
		}
	}
	if want := strings.TrimSpace(b.ExpectedSHA256); want != "" {
		if !hasCurrent || !strings.EqualFold(want, currentHash) {
			return ErrCASConflict
		}
	}
	return nil
}

func (s *ConfigService) configCurrentRevision(instanceID uint, filePath string) uint {
	var last model.InstanceConfigVersion
	if err := s.db.Where("instance_id = ? AND file_path = ?", instanceID, filePath).Order("id DESC").First(&last).Error; err == nil {
		return last.ID
	}
	return 0
}

func (s *ConfigService) checkConfigCAS(instanceID uint, filePath string, b CASBaseline) error {
	if !b.valid() {
		return fmt.Errorf("%w: 写入必须提供 expectedRevision 或 expectedSha256", ErrCASConflict)
	}
	revision := s.configCurrentRevision(instanceID, filePath)
	cur, err := s.Read(instanceID, filePath)
	if err != nil {
		// 新建文件只允许以 revision=0 为基线；读取失败不能当作空内容强制覆盖。
		if b.ExpectedRevision != nil && *b.ExpectedRevision == 0 && strings.TrimSpace(b.ExpectedSHA256) == "" {
			return nil
		}
		return ErrCASConflict
	}
	return compareCASBaseline(b, revision, sha256HexText(cur.Content), true)
}

// WriteWithCAS 在短路径锁内校验基线后写入配置，并在成功时生成版本。
func (s *ConfigService) WriteWithCAS(instanceID uint, filePath, content, message string, authorID uint, b CASBaseline) (uint, map[string]any, error) {
	var versionID uint
	var validation map[string]any
	err := withAgentPathLock(instanceID, filePath, func() error {
		if err := s.checkConfigCAS(instanceID, filePath, b); err != nil {
			return err
		}
		var werr error
		versionID, validation, werr = s.Write(instanceID, filePath, content, message, authorID, nil)
		return werr
	})
	return versionID, validation, err
}

// WriteFieldsWithCAS 按字段补丁写入配置，CAS 冲突时不推进版本。
func (s *ConfigService) WriteFieldsWithCAS(instanceID uint, filePath string, updates map[string]string, message string, authorID uint, b CASBaseline) (uint, map[string]any, error) {
	var versionID uint
	var validation map[string]any
	err := withAgentPathLock(instanceID, filePath, func() error {
		if err := s.checkConfigCAS(instanceID, filePath, b); err != nil {
			return err
		}
		var werr error
		versionID, validation, werr = s.WriteFields(instanceID, filePath, updates, message, authorID)
		return werr
	})
	return versionID, validation, err
}

// RollbackWithCAS 在回滚前校验当前基线，避免覆盖并发的配置变更。
func (s *ConfigService) RollbackWithCAS(instanceID uint, filePath string, versionID uint, message string, authorID uint, b CASBaseline) (uint, error) {
	var newVersionID uint
	err := withAgentPathLock(instanceID, filePath, func() error {
		if err := s.checkConfigCAS(instanceID, filePath, b); err != nil {
			return err
		}
		var rerr error
		newVersionID, rerr = s.Rollback(instanceID, filePath, versionID, message, authorID)
		return rerr
	})
	return newVersionID, err
}

// CheckFileCAS 校验当前文件与版本/摘要基线；返回 ErrCASConflict 时调用方不得执行任何写入。
func (s *FileService) CheckFileCAS(instanceID uint, path string, b CASBaseline) error {
	if !b.valid() {
		return fmt.Errorf("%w: 写入必须提供 expectedRevision 或 expectedSha256", ErrCASConflict)
	}
	var last model.FileVersion
	revision := uint(0)
	if err := s.db.Where("instance_id = ? AND file_path = ?", instanceID, path).Order("id DESC").First(&last).Error; err == nil {
		revision = last.ID
	}
	hasCurrent := true
	currentHash := ""
	if access, err := s.CheckPathAccess(instanceID, path); err == nil {
		hasCurrent = access.Exists
		if access.IsDir {
			return ErrCASConflict
		}
	} else {
		return ErrCASConflict
	}
	if strings.TrimSpace(b.ExpectedSHA256) != "" && hasCurrent {
		var err error
		currentHash, err = s.HashFile(instanceID, path)
		if err != nil {
			return ErrCASConflict
		}
	}
	return compareCASBaseline(b, revision, currentHash, hasCurrent)
}

// WithCAS 在短路径锁内校验基线后执行文件操作；回调返回错误时不产生新的业务写入。
func (s *FileService) WithCAS(instanceID uint, path string, b CASBaseline, fn func() error) error {
	return withAgentPathLock(instanceID, path, func() error {
		if err := s.CheckFileCAS(instanceID, path, b); err != nil {
			return err
		}
		return fn()
	})
}
