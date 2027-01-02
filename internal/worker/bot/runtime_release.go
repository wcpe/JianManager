package bot

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/platform/mcbotartifact"
)

const (
	releasesAPI  = "https://api.github.com/repos/wcpe/mcbot/releases/latest"
	binaryLimit  = mcbotartifact.MaxBytes
	releaseLimit = 2 << 20
)

var stableTag = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// 只解析已安装的干净主干构建。候选制品始终要求正式标签。
var runtimePseudoVersion = regexp.MustCompile(`^(v[0-9]+\.[0-9]+\.[0-9]+)-0\.([0-9]{14})-([a-f0-9]{12})$`)
var gitRevision = regexp.MustCompile(`^[a-f0-9]{40}$`)

func runtimePseudoBase(version string) (base, revision string) {
	m := runtimePseudoVersion.FindStringSubmatch(version)
	if m == nil || !stableTag.MatchString(m[1]) {
		return "", ""
	}
	if _, err := time.Parse("20060102150405", m[2]); err != nil {
		return "", ""
	}
	return m[1], m[3]
}

func validRuntimeVersion(version, revision, modified string) bool {
	if stableTag.MatchString(version) {
		return modified == "" || modified == "false"
	}
	base, short := runtimePseudoBase(version)
	return base != "" && modified == "false" && gitRevision.MatchString(revision) && strings.HasPrefix(revision, short)
}

// RuntimeInfo 是磁盘程序与当前平台官方稳定版的对照，握手版本号不能代表发行版。
type RuntimeInfo struct {
	CurrentVersion  string
	LatestVersion   string
	SHA256          string
	Platform        string
	UpdateAvailable bool
	Busy            bool
	Updated         bool
}

// ErrRuntimeBusy 表示有分片正在工作、状态不明或另一更新正在进行。
var ErrRuntimeBusy = errors.New("Bot 运行时正在使用或尚未就绪，请先结束任务并等待节点空闲")

// ErrReleaseChanged 表示确认与执行之间发布信息或本地程序改变。
var ErrReleaseChanged = errors.New("mcbot 版本或摘要有变化，请重新检查")

type runtimeAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}
type runtimeRelease struct {
	Tag        string         `json:"tag_name"`
	Prerelease bool           `json:"prerelease"`
	Draft      bool           `json:"draft"`
	Assets     []runtimeAsset `json:"assets"`
}

func runtimeAssetName() string {
	name := "mcbot-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func releaseBody(ctx context.Context, client *http.Client, endpoint string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("无效的 mcbot 发布端点")
	}
	req.Header.Set("User-Agent", "JianManager-Worker")
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("无法访问 mcbot 官方发布源")
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		return nil, fmt.Errorf("mcbot 发布源返回 HTTP %d", res.StatusCode)
	}
	return res.Body, nil
}

func latestRuntime(ctx context.Context, client *http.Client) (string, runtimeAsset, error) {
	body, err := releaseBody(ctx, client, releasesAPI)
	if err != nil {
		return "", runtimeAsset{}, err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, releaseLimit+1))
	var rel runtimeRelease
	if err != nil || len(b) > releaseLimit || json.Unmarshal(b, &rel) != nil || !stableTag.MatchString(rel.Tag) || rel.Draft || rel.Prerelease {
		return "", runtimeAsset{}, errors.New("无法确认 mcbot 正式发行版本")
	}
	var selected runtimeAsset
	for _, v := range rel.Assets {
		if v.Name != runtimeAssetName() {
			continue
		}
		digest, ok := strings.CutPrefix(v.Digest, "sha256:")
		decoded, err := hex.DecodeString(digest)
		if selected.Name != "" || !ok || err != nil || len(decoded) != sha256.Size || v.Size <= 0 || v.Size > binaryLimit {
			return "", runtimeAsset{}, errors.New("mcbot 平台资产重复或完整性信息无效")
		}
		v.Digest = strings.ToLower(digest)
		selected = v
	}
	if selected.Name == "" {
		return "", runtimeAsset{}, errors.New("最新正式版没有适配当前节点的 mcbot")
	}
	return rel.Tag, selected, nil
}

// 只比较已经严格验证过的三段数字，避免字典序把 v1.9 排在 v1.10 后面。
func newerRuntime(candidate, current string) bool {
	if base, _ := runtimePseudoBase(current); base != "" {
		// vX.Y.Z 的正式版排在对应的 vX.Y.Z-0.… 之后。
		if candidate == base {
			return true
		}
		current = base
	}
	left, right := stableTag.FindStringSubmatch(candidate), stableTag.FindStringSubmatch(current)
	if left == nil || right == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(left[i])
		b, _ := strconv.Atoi(right[i])
		if a != b {
			return a > b
		}
	}
	return false
}

type runtimeBuild struct {
	version  string
	revision string
}

// Go 的伪版本取决于构建时可见的标签。仅比较版本号会误把缺少当前提交的旧发布当成升级。
func includesRuntimeCommit(ctx context.Context, client *http.Client, revision, ref string) (bool, error) {
	if !gitRevision.MatchString(revision) || (!stableTag.MatchString(ref) && !gitRevision.MatchString(ref)) {
		return false, errors.New("缺少可核对的 mcbot 提交信息")
	}
	if revision == ref {
		return true, nil
	}
	body, err := releaseBody(ctx, client, "https://api.github.com/repos/wcpe/mcbot/compare/"+revision+"..."+ref+"?per_page=1")
	if err != nil {
		return false, err
	}
	defer body.Close()
	var result struct {
		Status string `json:"status"`
		Base   struct {
			SHA string `json:"sha"`
		} `json:"base_commit"`
		Ancestor struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	// 只接收两个提交的关系，忽略提交说明及文件列表。
	if json.NewDecoder(io.LimitReader(body, releaseLimit)).Decode(&result) != nil || result.Base.SHA != revision {
		return false, errors.New("无法确认 mcbot 提交关系，未切换版本")
	}
	switch result.Status {
	case "identical", "ahead":
		return result.Ancestor.SHA == revision, nil
	case "diverged", "behind":
		return false, nil
	default:
		return false, errors.New("无法识别 mcbot 提交关系，未切换版本")
	}
}

func inspectRuntimeImage(file string) (runtimeBuild, error) {
	return inspectBuild(file, false)
}

func inspectApprovedBuild(file string) (runtimeBuild, error) {
	return inspectBuild(file, true)
}

func inspectBuild(file string, approved bool) (runtimeBuild, error) {
	info, err := buildinfo.ReadFile(file)
	if err != nil || info.Path != "github.com/wcpe/mcbot/cmd/mcbot" || info.Main.Path != "github.com/wcpe/mcbot" {
		return runtimeBuild{}, errors.New("无法确认 mcbot 的模块与命令入口")
	}
	var osName, arch, revision, modified string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value
		case "GOOS":
			osName = s.Value
		case "GOARCH":
			arch = s.Value
		}
	}
	if osName != runtime.GOOS || arch != runtime.GOARCH {
		return runtimeBuild{}, errors.New("mcbot 与节点平台不匹配")
	}
	if !acceptedRuntimeBuild(info.Main.Version, revision, modified, approved) {
		return runtimeBuild{}, errors.New("无法确认 mcbot 的正式版本或干净主干构建信息")
	}
	return runtimeBuild{version: info.Main.Version, revision: revision}, nil
}

func imageDigest(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, binaryLimit+1))
	if err != nil || n > binaryLimit {
		return "", errors.New("无法核对 mcbot 文件摘要")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// 只从固定项目拼出已验证的标签和平台文件名，不使用请求或清单中的 URL。
func stageRuntime(ctx context.Context, client *http.Client, path, tag string, a runtimeAsset) (string, error) {
	body, err := releaseBody(ctx, client, "https://github.com/wcpe/mcbot/releases/download/"+tag+"/"+a.Name)
	if err != nil {
		return "", err
	}
	defer body.Close()
	f, err := os.CreateTemp(filepath.Dir(path), ".mcbot-stage-*")
	if err != nil {
		return "", errors.New("不能在 mcbot 所在目录准备更新")
	}
	staged := f.Name()
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hash), io.LimitReader(body, a.Size+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil || n != a.Size || hex.EncodeToString(hash.Sum(nil)) != a.Digest {
		_ = os.Remove(staged)
		return "", errors.New("mcbot 文件大小或 SHA-256 校验失败")
	}
	return staged, nil
}

// 仅独立批准的制品允许 Go 明确标记的工作区构建，不能作为官方更新候选。
func acceptedRuntimeBuild(version, revision, modified string, approved bool) bool {
	if approved && modified == "true" && strings.HasSuffix(version, "+dirty") && gitRevision.MatchString(revision) {
		return validRuntimeVersion(strings.TrimSuffix(version, "+dirty"), revision, "false")
	}
	return validRuntimeVersion(version, revision, modified)
}
