package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wcpe/JianManager/internal/version"
)

// 非 nil 即为 full。即使归档为空或损坏，也不能切换到在线来源。
var embeddedSource *string

func hasEmbeddedSource() bool { return embeddedSource != nil }

func prepareEmbeddedSource(mode InstallMode) (string, func(), error) {
	if !hasEmbeddedSource() {
		return "", func() {}, nil
	}
	dir, err := os.MkdirTemp("", ".jmctl-offline-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err := extractOfflineSource(dir, *embeddedSource, version.Version, mode, false); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("解包内置离线制品失败: %w", err)
	}
	return dir, cleanup, nil
}

func extractOfflineSource(dir, data, expected string, mode InstallMode, manifestOnly bool) error {
	z, err := zip.NewReader(strings.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	goos, arch := targetOSArch()
	prefix := "jmctl-full-" + goos + "-" + arch + "/"
	files := make(map[string]*zip.File)
	for _, file := range z.File {
		name, ok := strings.CutPrefix(file.Name, prefix)
		if !ok || !file.Mode().IsRegular() || !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:") || files[name] != nil {
			return errors.New("离线包目录、平台或文件名无效")
		}
		files[name] = file
	}
	// 只向全新私有目录写入由本机角色生成的固定文件名。
	if err := extractOfflineFile(dir, files, "manifest.json", maxReleaseManifestSize); err != nil {
		return err
	}
	manifest, err := LoadArtifactManifest(dir)
	if err != nil {
		return err
	}
	if manifest.FormatVersion != 1 || manifest.Version != expected || manifest.OS != goos || manifest.Arch != arch || len(manifest.Artifacts) != 3 {
		return errors.New("离线包清单格式、版本、平台或组件数量不匹配")
	}
	roles, err := releaseRoles(mode)
	if err != nil {
		return err
	}
	for _, role := range roles {
		entry, err := releaseArtifact(manifest, role, installBinaryName(role))
		if err != nil {
			return err
		}
		if manifestOnly {
			file := files[entry.File]
			if file == nil || file.UncompressedSize64 != uint64(entry.Size) {
				return fmt.Errorf("离线包文件缺失或大小异常: %s", entry.File)
			}
			continue
		}
		if err := extractOfflineFile(dir, files, entry.File, entry.Size); err != nil {
			return err
		}
	}
	// 与 --source 共用 PlanLocalInstall，在写入安装目录前校验每件 SHA-256。
	return nil
}

func extractOfflineFile(dir string, files map[string]*zip.File, name string, limit int64) error {
	file := files[name]
	if file == nil || file.UncompressedSize64 == 0 || file.UncompressedSize64 > uint64(limit) {
		return fmt.Errorf("离线包文件缺失或大小异常: %s", name)
	}
	in, err := file.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(out, io.LimitReader(in, limit+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if n != int64(file.UncompressedSize64) {
		return fmt.Errorf("离线制品大小不匹配: %s", name)
	}
	return closeErr
}
