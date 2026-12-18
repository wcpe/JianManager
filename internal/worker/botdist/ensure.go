// Package botdist 实现 bot-worker dist 的自愈下发：
// Worker 启动后经既有 CP gRPC 通道拉取内嵌归档，物化到 <dataroot>/opt/bot-worker/。
// 运行时依赖不随归档分发，由节点受控项目根提供；ESM 经 node_modules 链接解析。
package botdist

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"context"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// nodeUUIDHeader / nodeSecretHeader 节点身份 gRPC metadata header 名（与 CP 侧约定一致）。
const (
	nodeUUIDHeader   = "node-uuid"
	nodeSecretHeader = "node-secret"
)

// Options 自愈参数。
type Options struct {
	// CPAddr Control Plane gRPC 地址（与注册/心跳同源）。
	CPAddr string
	// NodeUUID / NodeSecret 节点身份（CP 侧与重注册同源校验）。
	NodeUUID   string
	NodeSecret string
	// Dir 物化目标目录（<dataroot>/opt/bot-worker）。
	Dir string
	// GlobalNodeModules node_modules 链接目标（托管全局包的 node_modules 布局目录）。
	GlobalNodeModules string
	// client 测试注入的 gRPC 客户端；nil 时按 CPAddr 自建连接。
	client workerpb.WorkerServiceClient
}

// localManifestName 物化目录内记录归档指纹的清单文件名。
const localManifestName = ".jm-manifest.json"

type localManifest struct {
	SHA256  string `json:"sha256"`
	Version string `json:"version"`
}

// Ensure 自愈 bot-worker dist：与 CP 内嵌归档比对指纹，不一致则拉取并原子换新，
// 每次都补齐 node_modules 链接。返回入口脚本绝对路径。
//
// ## 入口路径为什么不能写死 `<Dir>/index.js`
//
// CP 内嵌的归档是**整个 bot-worker 包**（含 `dist/`、`package.json`），
// 所以解包后入口在 `<Dir>/dist/index.js`；但旧实现硬写 `<Dir>/index.js`，
// 于是每次自愈都报「归档物化后缺少入口脚本（归档内容异常）」，
// 然后回退到相对路径 `apps/bot-worker/dist/index.js`。
//
// 回退后的相对路径是致命的：`Manager.Start` 会拿它的 dirname 当 distDir 去扫
// `node_modules` 祖先链，而 Worker 进程的 cwd 是部署目录，向上永远到不了
// `<dataDir>/opt/bot-worker/node_modules`——于是报「bot 依赖未在同一目录完整安装」，
// 而依赖其实就在那里。
//
// 因此这里按实际布局探测，两种都认。
func Ensure(ctx context.Context, opts Options) (string, error) {
	// 两种可能的入口布局：归档根目录直接有 index.js，或包了一层 dist/。
	detectEntry := func() (string, bool) {
		for _, candidate := range []string{
			filepath.Join(opts.Dir, "index.js"),
			filepath.Join(opts.Dir, "dist", "index.js"),
		} {
			if fileExists(candidate) {
				return candidate, true
			}
		}
		return "", false
	}

	entry, entryExists := detectEntry()
	if !entryExists {
		entry = filepath.Join(opts.Dir, "index.js") // 占位：后续以 detectEntry 的结果为准
	}
	known := readLocalSHA(opts.Dir)
	if !entryExists {
		known = "" // 清单在但脚本没了：视为本地无，强制重拉
	}

	resp, err := fetchArchive(ctx, opts, known)
	switch {
	case err != nil || !resp.Success:
		reason := ""
		if err != nil {
			reason = err.Error()
		} else {
			reason = resp.Error
		}
		if fileExists(entry) {
			slog.Warn("bot-worker 归档拉取未成，沿用本地已物化副本", "reason", reason)
			if lerr := ensureNodeModulesLink(opts.Dir, opts.GlobalNodeModules); lerr != nil {
				slog.Warn("bot-worker node_modules 链接补齐失败", "error", lerr)
			}
			return entry, nil
		}
		return "", fmt.Errorf("bot-worker dist 不可用（本地无副本且拉取失败：%s）", reason)
	case resp.Sha256 == known && known != "":
		// 指纹一致：沿用本地，仅补链接。
	case len(resp.Archive) == 0:
		return "", fmt.Errorf("CP 报告新指纹 %.12s… 但未回归档字节（协议异常）", resp.Sha256)
	default:
		sum := sha256.Sum256(resp.Archive)
		if got := hex.EncodeToString(sum[:]); got != resp.Sha256 {
			return "", fmt.Errorf("bot-worker 归档校验失败：期望 %.12s… 实得 %.12s…", resp.Sha256, got)
		}
		if err := swapIn(opts.Dir, resp.Archive, localManifest{SHA256: resp.Sha256, Version: resp.Version}); err != nil {
			return "", fmt.Errorf("物化 bot-worker dist 失败: %w", err)
		}
		slog.Info("bot-worker dist 已更新", "version", resp.Version, "sha256", resp.Sha256[:12], "dir", opts.Dir)
	}

	if err := ensureNodeModulesLink(opts.Dir, opts.GlobalNodeModules); err != nil {
		// 链接失败不致命：ESM 解析会缺依赖，但 CheckDeps 会在 spawn 前给可操作报错。
		slog.Warn("bot-worker node_modules 链接创建失败", "error", err)
	}
	// 物化/换新后重新探测一次入口（布局可能刚变）
	finalEntry, ok := detectEntry()
	if !ok {
		return "", fmt.Errorf("归档物化后找不到入口脚本（试过 %s 与 %s；归档内容异常）",
			filepath.Join(opts.Dir, "index.js"), filepath.Join(opts.Dir, "dist", "index.js"))
	}
	return finalEntry, nil
}

// fetchArchive 经既有 CP gRPC 通道拉取归档（注册/心跳同通道，NAT 节点天然可达）。
func fetchArchive(ctx context.Context, opts Options, known string) (*workerpb.FetchBotWorkerArchiveResponse, error) {
	client := opts.client
	if client == nil {
		conn, err := grpc.NewClient(opts.CPAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		client = workerpb.NewWorkerServiceClient(conn)
	}
	fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// 节点身份经 metadata 出示（CP 侧统一节点鉴权拦截器要求 metadata；
	// 请求体里的字段保留兼容老 CP）。
	fctx = metadata.AppendToOutgoingContext(fctx, nodeUUIDHeader, opts.NodeUUID, nodeSecretHeader, opts.NodeSecret)
	return client.FetchBotWorkerArchive(fctx, &workerpb.FetchBotWorkerArchiveRequest{
		NodeUuid:    opts.NodeUUID,
		NodeSecret:  opts.NodeSecret,
		KnownSha256: known,
	})
}

func readLocalSHA(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, localManifestName))
	if err != nil {
		return ""
	}
	var m localManifest
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return m.SHA256
}

// swapIn 把归档解压到临时目录后原子换入 dir（旧目录先挪 .old 再删，失败可回滚现场）。
func swapIn(dir string, archive []byte, m localManifest) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	tmp := dir + ".tmp"
	old := dir + ".old"
	_ = os.RemoveAll(tmp)
	_ = os.RemoveAll(old)
	if err := extractTarGz(archive, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("序列化 bot-worker 清单失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, localManifestName), raw, 0o644); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if fileExists(dir) || dirExists(dir) {
		if err := os.Rename(dir, old); err != nil {
			_ = os.RemoveAll(tmp)
			return fmt.Errorf("挪开旧目录失败（bot-worker 是否在运行占用？）: %w", err)
		}
	}
	if err := os.Rename(tmp, dir); err != nil {
		// 换入失败：把旧目录挪回去，现场不破坏。
		if rollbackErr := os.Rename(old, dir); rollbackErr != nil {
			_ = os.RemoveAll(tmp)
			return fmt.Errorf("换入 bot-worker 目录失败: %w；回滚旧目录失败: %v", err, rollbackErr)
		}
		_ = os.RemoveAll(tmp)
		return err
	}
	_ = os.RemoveAll(old)
	return nil
}

// extractTarGz 解压 embed-botworker 产出的归档（仅常规文件），拒绝路径穿越。
func extractTarGz(archive []byte, dst string) error {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue // 归档由 embed-botworker 生成，只含常规文件；其余一律忽略
		}
		name := filepath.FromSlash(hdr.Name)
		if filepath.IsAbs(name) || strings.Contains(hdr.Name, "..") {
			return fmt.Errorf("归档含非法路径: %q", hdr.Name)
		}
		p := filepath.Join(dst, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, tr); err != nil { //nolint:gosec // 归档为 CP 构建期产物且已过 sha256 校验
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
}

// ensureNodeModulesLink 在 dist 同级补齐 node_modules 链接 →托管全局包目录，
// 使 ESM 的 import 从 <dir>/index.js 就近解析到全局装的 mineflayer（NODE_PATH 只救 CJS）。
// Windows 用 junction（mklink /J，无需特权），其余平台 symlink。
func ensureNodeModulesLink(dir, target string) error {
	if target == "" {
		return nil
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return fmt.Errorf("创建链接目标失败: %w", err)
	}
	link := filepath.Join(dir, "node_modules")
	if fi, err := os.Lstat(link); err == nil {
		// 就位检测双通道：symlink 走 EvalSymlinks；Windows junction 不被 EvalSymlinks
		// 解析（Go 视 mount point 非 symlink），用 Readlink 直读 reparse 目标比对。
		if cur, rerr := os.Readlink(link); rerr == nil && samePath(cur, target) {
			return nil
		}
		if resolved, rerr := filepath.EvalSymlinks(link); rerr == nil {
			want, werr := filepath.EvalSymlinks(target)
			if werr == nil && resolved == want {
				return nil // 已就位
			}
		}
		// 指向不对/残留实体：symlink、junction、空目录都能被 Remove 掉；
		// 非空真目录删不掉——那是用户手工放的依赖，不覆写，保留并沿用。
		if err := os.Remove(link); err != nil {
			if fi.IsDir() {
				slog.Warn("bot-worker/node_modules 是非空真目录，保留不覆写", "path", link)
				return nil
			}
			return err
		}
	}
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS != "windows" {
			return err
		}
		// Windows 非开发者模式 symlink 需特权：降级 junction（目录联接，无需特权）。
		out, jerr := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
		if jerr != nil {
			return fmt.Errorf("创建 junction 失败: %v（%s）", jerr, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// samePath 归一后比较两个路径是否同一位置（Windows 大小写不敏感）。
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
