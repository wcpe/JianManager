package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/wcpe/JianManager/proto/workerpb"
	"strings"
	"time"
)

// VerifyCAS 校验当前插件文件摘要；用于启停/删除及审批回放的目标漂移复核。
func (s *PluginService) VerifyCAS(instanceID uint, dir, name, expectedSHA256 string) error {
	if strings.TrimSpace(expectedSHA256) == "" {
		return ErrPluginCASRequired
	}
	actual, err := s.currentPluginHash(instanceID, dir, name)
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(expectedSHA256), actual) {
		return ErrPluginCASConflict
	}
	return nil
}

// VerifyDeployCAS 校验覆盖部署目标的摘要；目标不存在时只能走 overwrite=false 新建路径。
func (s *PluginService) VerifyDeployCAS(instanceID uint, dir, filename, expectedSHA256 string) error {
	return s.VerifyCAS(instanceID, dir, filename, expectedSHA256)
}

// VerifyDeployAssetCAS 根据制品自身文件名校验覆盖目标摘要。
func (s *PluginService) VerifyDeployAssetCAS(instanceID uint, dir string, assetID uint, expectedSHA256 string) error {
	assets, err := s.loadBatchAssets([]uint{assetID})
	if err != nil || len(assets) != 1 {
		return ErrInvalidPluginAsset
	}
	return s.VerifyDeployCAS(instanceID, dir, assets[0].filename, expectedSHA256)
}

func (s *PluginService) currentPluginHash(instanceID uint, dir, name string) (string, error) {
	dir = normalizeDir(dir)
	if err := validatePluginFileName(dir, name); err != nil {
		return "", err
	}
	inst, worker, err := s.client(instanceID)
	if err != nil {
		return "", err
	}
	actual, err := s.resolveActualName(inst.UUID, worker, dir, name)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := worker.ReadFile(ctx, &workerpb.ReadFileRequest{InstanceUuid: inst.UUID, Path: dir + "/" + actual})
	if err != nil {
		return "", fmt.Errorf("读取插件摘要失败: %w", err)
	}
	if resp == nil || resp.Truncated {
		return "", ErrPluginCASConflict
	}
	sum := sha256.Sum256(resp.Content)
	return hex.EncodeToString(sum[:]), nil
}
