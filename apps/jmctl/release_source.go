package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/platform/httpclient"
	"github.com/wcpe/JianManager/internal/version"
)

const latestReleaseAPI = "https://api.github.com/repos/wcpe/JianManager/releases/latest"

// 只读正式版标签，不使用响应中的下载链接。后续请求统一从固定仓库和标签构造。
func latestReleaseTag(ctx context.Context, client *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseAPI, nil)
	if err != nil {
		return "", err
	}
	resp, err := httpclient.WithoutRedirects(client).Do(req)
	if err != nil {
		return "", fmt.Errorf("查询最新正式版失败: %w", httpclient.ArtifactError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("查询最新正式版失败: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseManifestSize+1))
	if err != nil {
		return "", fmt.Errorf("读取最新正式版失败: %w", err)
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if len(data) > maxReleaseManifestSize || json.Unmarshal(data, &release) != nil ||
		release.Draft || release.Prerelease || !strings.HasPrefix(release.Tag, "v") ||
		!releaseVersionPattern.MatchString(release.Tag[1:]) || !validInstallVersion(release.Tag) {
		return "", errors.New("最新正式版元数据无效，需要正式标签 vX.Y.Z")
	}
	return release.Tag, nil
}

func fetchUpgradeRelease(ctx context.Context, requested, dir string, mode InstallMode, manifestOnly bool) (ArtifactManifest, error) {
	if requested == "" {
		policy, err := httpclient.NewArtifactPolicy([]string{"api.github.com"})
		if err != nil {
			return ArtifactManifest{}, err
		}
		client := policy.Client(&http.Client{Timeout: 30 * time.Second}, "jmctl-version")
		defer client.CloseIdleConnections()
		requested, err = latestReleaseTag(ctx, client)
		if err != nil {
			return ArtifactManifest{}, err
		}
	}
	base, pinned, err := resolveReleaseSource("", requested, "")
	if err != nil {
		return ArtifactManifest{}, err
	}
	client, err := releaseClient(base, nil)
	if err != nil {
		return ArtifactManifest{}, err
	}
	defer client.CloseIdleConnections()
	return fetchRelease(ctx, client, base, pinned, dir, mode, manifestOnly)
}

type upgradeSource struct {
	dir       string
	kind      string
	manifest  ArtifactManifest
	artifacts map[string]PlannedArtifact
	cleanup   func()
}

func prepareUpgradeSource(ctx context.Context, source, version string, mode InstallMode) (string, func(), error) {
	input, err := openUpgradeSource(ctx, source, version, mode, false)
	if err != nil {
		return "", nil, err
	}
	return input.dir, input.cleanup, nil
}

func openUpgradeSource(ctx context.Context, source, requested string, mode InstallMode, manifestOnly bool) (upgradeSource, error) {
	if err := ctx.Err(); err != nil {
		return upgradeSource{}, err
	}
	roles, err := releaseRoles(mode)
	if err != nil {
		return upgradeSource{}, err
	}
	if hasEmbeddedSource() && source != "" {
		return upgradeSource{}, fmt.Errorf("%w: full 仅使用内置离线制品，不能同时指定 --source", errUsage)
	}
	if source != "" && strings.TrimSpace(source) == "" || requested != "" && !validInstallVersion(requested) {
		return upgradeSource{}, fmt.Errorf("%w: 无效的来源或版本", errUsage)
	}
	input := upgradeSource{kind: "local", cleanup: func() {}}
	if source != "" {
		input.dir, err = filepath.Abs(strings.TrimSpace(source))
	} else {
		input.dir, err = os.MkdirTemp("", ".jmctl-release-")
		if err == nil {
			temp := input.dir
			input.cleanup = func() { _ = os.RemoveAll(temp) }
		}
	}
	if err != nil {
		return upgradeSource{}, err
	}
	if hasEmbeddedSource() {
		input.kind = "offline"
		err = extractOfflineSource(input.dir, *embeddedSource, version.Version, mode, manifestOnly)
	}
	if source == "" && !hasEmbeddedSource() {
		input.kind = "online"
		input.manifest, err = fetchUpgradeRelease(ctx, requested, input.dir, mode, manifestOnly)
	} else if err == nil {
		input.manifest, err = LoadArtifactManifest(input.dir)
	}
	if err == nil {
		err = input.verify(ctx, requested, roles, manifestOnly)
	}
	if err != nil {
		input.cleanup()
		return upgradeSource{}, err
	}
	return input, nil
}

func (input *upgradeSource) verify(ctx context.Context, requested string, roles []string, manifestOnly bool) error {
	actual := input.manifest.Version
	if requested != "" && strings.TrimPrefix(actual, "v") != strings.TrimPrefix(requested, "v") {
		return fmt.Errorf("目标版本不匹配: 需要 %s，实际 %s", requested, actual)
	}
	goos, arch := targetOSArch()
	if !manifestOnly {
		input.artifacts = make(map[string]PlannedArtifact, len(roles))
	}
	for _, role := range roles {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry, err := input.manifest.SelectArtifact(role, goos, arch)
		if err != nil {
			return err
		}
		if !manifestOnly {
			path, err := VerifyArtifact(input.dir, entry)
			if err != nil {
				return err
			}
			input.artifacts[role] = PlannedArtifact{Entry: entry, SourcePath: path}
		}
	}
	return nil
}
