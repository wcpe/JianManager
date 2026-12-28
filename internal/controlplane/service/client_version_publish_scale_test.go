package service

import (
	"bytes"
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// publishPatchTestFileNamed 上传一份制品并构造 manifest 条目（路径可指定）。
func publishPatchTestFileNamed(t *testing.T, svc *ClientVersionService, content []byte, path string) ManifestFile {
	t.Helper()
	asset, err := svc.PublishFile(bytes.NewReader(content), PublishFileParams{Filename: path, Codec: "none"})
	require.NoError(t, err)
	return ManifestFile{
		Path:     path,
		SHA256:   sha256hex(content),
		MD5:      md5hex(content),
		Size:     int64(len(content)),
		Sync:     "strict",
		Artifact: ManifestArtifact{SHA256: asset.SHA256, Size: asset.Size, Codec: asset.Codec},
	}
}

// 清单规模与补丁调度使用独立的内存制品元数据。真实上传、编解码与损坏制品由相邻集成用例覆盖。
func scaleFiles(version string, n int) []ManifestFile {
	files := make([]ManifestFile, n)
	for i := range files {
		content := []byte(fmt.Sprintf("%s-%d-payload", version, i))
		digest := sha256hex(content)
		files[i] = ManifestFile{Path: fmt.Sprintf("mods/f%d.bin", i), SHA256: digest, MD5: md5hex(content), Size: int64(len(content)), Sync: "strict", Artifact: ManifestArtifact{SHA256: digest, Size: int64(len(content)), Codec: "none"}}
	}
	return files
}

func TestClientVersion_PublishManyFilesScale(t *testing.T) {
	svc, _, _ := newClientVersionPatchFixture(t)
	const n = 2000
	first, next := scaleFiles("v1", n), scaleFiles("v2", n)
	_, err := svc.PublishVersion("skyblock-s1", PublishVersionParams{Files: first, ManagedDirs: []string{"mods"}})
	require.NoError(t, err)
	var calls atomic.Int32
	_, err = svc.publishVersion("skyblock-s1", PublishVersionParams{Files: next, ManagedDirs: []string{"mods"}}, func(_ context.Context, old, updated ManifestFile) (*ManifestPatch, bool, error) {
		calls.Add(1)
		return &ManifestPatch{OldSHA256: old.SHA256, NewSHA256: updated.SHA256, Artifact: ManifestArtifact{SHA256: sha256hex([]byte(old.SHA256 + updated.SHA256)), Codec: manifestPatchCodec, Size: 1}}, true, nil
	})
	require.NoError(t, err)
	require.EqualValues(t, n, calls.Load())
	manifest, err := svc.BuildManifest("skyblock-s1")
	require.NoError(t, err)
	require.Len(t, manifest.Files, n)
	for i, file := range manifest.Files {
		require.Equal(t, next[i].Path, file.Path)
		require.NotNil(t, file.Patch)
		require.Equal(t, first[i].SHA256, file.Patch.OldSHA256)
		require.Equal(t, next[i].SHA256, file.Patch.NewSHA256)
	}
}

func TestClientVersion_PatchBudgetExceededSkipsPatches(t *testing.T) {
	svc, _, _ := newClientVersionPatchFixture(t)
	const n = 50
	_, err := svc.PublishVersion("skyblock-s1", PublishVersionParams{Files: scaleFiles("v1", n)})
	require.NoError(t, err)
	svc.SetPatchBudget(time.Millisecond)
	var started atomic.Int32
	files := scaleFiles("v2", n)
	// 在途任务等预算结束才交还工作槽，触发超时不依赖 CPU 速度或 zstd 是否安装。
	_, err = svc.publishVersion("skyblock-s1", PublishVersionParams{Files: files}, func(ctx context.Context, _, _ ManifestFile) (*ManifestPatch, bool, error) {
		started.Add(1)
		<-ctx.Done()
		return nil, false, nil
	})
	require.NoError(t, err)
	require.LessOrEqual(t, int(started.Load()), patchBuildMaxWorkers)
	manifest, err := svc.BuildManifest("skyblock-s1")
	require.NoError(t, err)
	require.Equal(t, files, manifest.Files)
}

// 回归：单个文件 patch 构建失败（坏 zstd 制品）只跳过该文件补丁，发布整体成功。
// 修复前该错误会冒泡成 500 INTERNAL_ERROR 使整个发布报废。
func TestClientVersion_PatchBuildFailureSkipsFile(t *testing.T) {
	versionSvc, _, _ := newClientVersionPatchFixture(t)

	// v1：正常内容。
	oldFile := publishPatchTestFileNamed(t, versionSvc, []byte("v1 content"), "mods/corrupt.bin")
	_, err := versionSvc.PublishVersion("skyblock-s1", PublishVersionParams{Files: []ManifestFile{oldFile}})
	require.NoError(t, err)

	// v2：声明 codec=zstd 但内容不是合法 zstd 流——patch 物化解码失败（修复前 → 发布 500）。
	garbage := []byte("this-is-not-a-valid-zstd-stream")
	asset, err := versionSvc.PublishFile(bytes.NewReader(garbage), PublishFileParams{Filename: "corrupt.bin", Codec: "none"})
	require.NoError(t, err)
	newFile := ManifestFile{
		Path:     "mods/corrupt.bin",
		SHA256:   sha256hex(garbage),
		MD5:      md5hex(garbage),
		Size:     int64(len(garbage)),
		Sync:     "strict",
		Artifact: ManifestArtifact{SHA256: asset.SHA256, Size: asset.Size, Codec: "zstd"},
	}
	_, err = versionSvc.PublishVersion("skyblock-s1", PublishVersionParams{Files: []ManifestFile{newFile}})
	require.NoError(t, err, "patch 构建失败必须降级跳过而不是 500")

	manifest, err := versionSvc.BuildManifest("skyblock-s1")
	require.NoError(t, err)
	require.Len(t, manifest.Files, 1)
	require.Nil(t, manifest.Files[0].Patch, "构建失败的文件不应带 patch")
	require.Equal(t, newFile.Artifact.SHA256, manifest.Files[0].Artifact.SHA256)
}
