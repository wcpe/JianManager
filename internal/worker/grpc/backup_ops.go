package grpc

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wcpe/JianManager/internal/worker/storage"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// backupsSubdir 是节点数据根下存放备份归档的子目录（相对数据根）。
// 备份归档与制品库（var/artifacts）平级，整类便于浏览/迁移/归档。
const backupsSubdir = "var/backups"

const backupChecksumAlgo = "sha256"

// backupRuntimeExcludes 备份时排除的运行态/可再生文件，与一键复制的排除一致。
// 关键：运行中的服务端对 world/session.lock 持有独占锁，Windows 上读它会报
// 「另一进程锁定了文件」导致整次备份失败；logs/cache/usercache 等为可再生运行态，无需入备份。
var backupRuntimeExcludes = []string{"session.lock", "logs", "cache", "usercache.json", "*.pid", "libraries/.cache"}

// CreateBackup 将实例工作目录打包为 tar.gz 落到节点数据根 var/backups/<instanceID>/。
// 全量备份打包全部常规文件；增量备份据 base_manifest 仅打包新增或变化（size/mtime 不同）的文件。
// 无论增量与否都返回「本次备份后工作目录的完整清单」，供 Control Plane 持久化，
// 作为下一次增量的基准与链式恢复的依据（增量链由 CP 维护，Worker 无状态）。
// 若 storage 非空且 type!=local，则打包后把归档上传到该远程后端。
func (s *Server) CreateBackup(ctx context.Context, req *workerpb.CreateBackupRequest) (*workerpb.CreateBackupResponse, error) {
	inst, ok := s.manager.GetInstance(req.InstanceUuid)
	if !ok {
		return &workerpb.CreateBackupResponse{Success: false, Error: fmt.Sprintf("实例 %s 未注册", req.InstanceUuid)}, nil
	}
	workDir := strings.TrimSpace(inst.WorkDir)
	if workDir == "" {
		return &workerpb.CreateBackupResponse{Success: false, Error: "实例工作目录为空"}, nil
	}
	if s.root == nil {
		return &workerpb.CreateBackupResponse{Success: false, Error: "节点未配置数据根"}, nil
	}

	// 增量基准：path -> 指纹。增量时跳过 size 与 mtime 均未变的文件。
	base := map[string]*workerpb.BackupManifestEntry{}
	if req.Incremental {
		for _, e := range req.BaseManifest {
			base[e.Path] = e
		}
	}

	relPath := backupRelPath(req.InstanceUuid, req.BackupUuid)
	absPath := s.root.Abs(relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return &workerpb.CreateBackupResponse{Success: false, Error: fmt.Sprintf("创建备份目录失败: %v", err)}, nil
	}

	manifest, packed, size, checksum, err := writeBackupArchive(absPath, workDir, base, req.Incremental)
	if err != nil {
		_ = os.Remove(absPath)
		return &workerpb.CreateBackupResponse{Success: false, Error: backupArchiveError(err)}, nil
	}

	resp := &workerpb.CreateBackupResponse{
		Success:        true,
		RelPath:        relPath,
		SizeBytes:      size,
		FileCount:      packed,
		Manifest:       manifest,
		ChecksumSha256: checksum,
		ChecksumAlgo:   backupChecksumAlgo,
	}

	// 远程存储：打包完成后上传归档。本地备份（storage 空或 local）不上传。
	if spec := req.Storage; spec != nil && spec.Type != "" && spec.Type != storage.TypeLocal {
		backend, berr := storage.New(specToConfig(spec))
		if berr != nil {
			_ = os.Remove(absPath)
			return &workerpb.CreateBackupResponse{Success: false, Error: fmt.Sprintf("初始化远程存储失败: %v", berr)}, nil
		}
		key := storage.ObjectKey(spec.Prefix, req.InstanceUuid, req.BackupUuid)
		if uerr := backupUpload(ctx, backend, absPath, key); uerr != nil {
			_ = os.Remove(absPath)
			return &workerpb.CreateBackupResponse{Success: false, Error: fmt.Sprintf("上传远程存储失败: %v", uerr)}, nil
		}
		resp.StorageKey = key
	}

	return resp, nil
}

// RestoreBackup 按 rel_paths 顺序回放归档到实例工作目录（全量基在前，增量依次覆盖）。
// 远程归档（storage 非空且 type!=local）先据 storage_keys 拉回本地再回放。
func (s *Server) RestoreBackup(ctx context.Context, req *workerpb.RestoreBackupRequest) (*workerpb.RestoreBackupResponse, error) {
	inst, ok := s.manager.GetInstance(req.InstanceUuid)
	if !ok {
		return &workerpb.RestoreBackupResponse{Success: false, Error: fmt.Sprintf("实例 %s 未注册", req.InstanceUuid)}, nil
	}
	workDir := strings.TrimSpace(inst.WorkDir)
	if workDir == "" {
		return &workerpb.RestoreBackupResponse{Success: false, Error: "实例工作目录为空"}, nil
	}
	if s.root == nil {
		return &workerpb.RestoreBackupResponse{Success: false, Error: "节点未配置数据根"}, nil
	}
	if len(req.RelPaths) == 0 {
		return &workerpb.RestoreBackupResponse{Success: false, Error: "备份链为空"}, nil
	}

	var backend storage.Backend
	if spec := req.Storage; spec != nil && spec.Type != "" && spec.Type != storage.TypeLocal {
		b, berr := storage.New(specToConfig(spec))
		if berr != nil {
			return &workerpb.RestoreBackupResponse{Success: false, Error: fmt.Sprintf("初始化远程存储失败: %v", berr)}, nil
		}
		backend = b
	}

	archives := make([]string, 0, len(req.RelPaths))
	for i, rel := range req.RelPaths {
		abs := s.root.Abs(rel)
		// 远程归档：本地缺失则按对应 key 拉回。
		if backend != nil {
			if _, statErr := os.Stat(abs); statErr != nil {
				key := ""
				if i < len(req.StorageKeys) {
					key = req.StorageKeys[i]
				}
				if key == "" {
					return &workerpb.RestoreBackupResponse{Success: false, Error: fmt.Sprintf("缺少远程对象键: %s", rel)}, nil
				}
				if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
					return &workerpb.RestoreBackupResponse{Success: false, Error: fmt.Sprintf("创建本地缓存目录失败: %v", err)}, nil
				}
				if derr := backupDownload(ctx, backend, key, abs); derr != nil {
					return &workerpb.RestoreBackupResponse{Success: false, Error: fmt.Sprintf("拉取远程归档失败: %v", derr)}, nil
				}
			}
		}
		if err := verifyBackupChecksum(abs, checksumAt(req.ChecksumSha256, i)); err != nil {
			return &workerpb.RestoreBackupResponse{Success: false, Error: backupArchiveError(err)}, nil
		}
		archives = append(archives, abs)
	}

	restored, err := restoreBackupChain(archives, workDir, runtime.GOOS == "windows")
	if err != nil {
		return &workerpb.RestoreBackupResponse{Success: false, Error: backupArchiveError(err)}, nil
	}
	return &workerpb.RestoreBackupResponse{Success: true, RestoredFiles: restored}, nil
}

// TestStorageBackend 对远程备份存储做一次非破坏性读写删除探测。
func (s *Server) TestStorageBackend(ctx context.Context, req *workerpb.TestStorageBackendRequest) (*workerpb.TestStorageBackendResponse, error) {
	if req.Storage == nil || strings.TrimSpace(req.Storage.Type) == "" || req.Storage.Type == storage.TypeLocal {
		return &workerpb.TestStorageBackendResponse{Success: false, Error: "缺少远程存储参数", ErrorCode: "CONFIG_INVALID"}, nil
	}
	started := time.Now()
	if err := storage.Probe(ctx, specToConfig(req.Storage)); err != nil {
		return &workerpb.TestStorageBackendResponse{
			Success:   false,
			Error:     err.Error(),
			LatencyMs: time.Since(started).Milliseconds(),
			ErrorCode: classifyStorageProbeError(err),
		}, nil
	}
	return &workerpb.TestStorageBackendResponse{Success: true, LatencyMs: time.Since(started).Milliseconds()}, nil
}

func classifyStorageProbeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "TIMEOUT"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "401") || strings.Contains(msg, "403") || strings.Contains(msg, "unauthorized") || strings.Contains(msg, "forbidden") || strings.Contains(msg, "permission"):
		return "AUTH_FAILED"
	case strings.Contains(msg, "no such host") || strings.Contains(msg, "connection") || strings.Contains(msg, "connect") || strings.Contains(msg, "refused"):
		return "NETWORK_ERROR"
	case strings.Contains(msg, "不支持") || strings.Contains(msg, "无需远程"):
		return "CONFIG_INVALID"
	default:
		return "PROBE_FAILED"
	}
}

// uploadFile 把本地归档以 key 上传到远程后端（流式，不全量载入内存）。
func backupUpload(ctx context.Context, b storage.Backend, absPath, key string) error {
	f, err := os.Open(absPath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	return b.Upload(ctx, key, f, info.Size())
}

// downloadFile 把远程 key 拉取并写入本地 absPath（流式）。
func backupDownload(ctx context.Context, b storage.Backend, key, absPath string) error {
	rc, err := b.Download(ctx, key)
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.Create(absPath)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, rc)
	return err
}

// specToConfig 把 proto 传输参数转换为 storage 包配置（凭证已由 CP 解析）。
func specToConfig(spec *workerpb.StorageBackendSpec) storage.Config {
	return storage.Config{
		Type:      spec.Type,
		Endpoint:  spec.Endpoint,
		Bucket:    spec.Bucket,
		Region:    spec.Region,
		Prefix:    spec.Prefix,
		AccessKey: spec.AccessKey,
		SecretKey: spec.SecretKey,
		UseSSL:    spec.UseSsl,
	}
}

// backupRelPath 计算备份归档相对数据根的路径：var/backups/<instanceUUID>/<backupUUID>.tar.gz。
// 以实例 UUID 分目录，便于整实例备份浏览与清理；以「/」分隔保证便携登记。
func backupRelPath(instanceUUID, backupUUID string) string {
	return backupsSubdir + "/" + instanceUUID + "/" + backupUUID + ".tar.gz"
}

// 清单键只用于增量比对，恢复时始终使用 tar 中的原始文件名。filepath.Rel
// 生成的规范路径不以 ./ 开头，故编码键不会与已有的 UTF-8 路径冲突。
func backupManifestKey(relSlash string) string {
	if utf8.ValidString(relSlash) {
		return relSlash
	}
	return "./raw/" + base64.RawURLEncoding.EncodeToString([]byte(relSlash))
}

// 文件系统错误也可能携带原始路径，不能让失败回执再次因字符串编码无效而丢失。
func backupArchiveError(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	if !utf8.ValidString(err.Error()) {
		return "归档文件操作失败，错误信息包含无效编码"
	}
	return err.Error()
}

// writeBackupArchive 遍历 workDir 写出 tar.gz 归档。
// base 非空（增量）时仅打包新增或变化的常规文件；始终返回工作目录的完整清单。
// 返回：完整清单、本次实际打包文件数、归档字节数、归档 SHA-256。
func writeBackupArchive(absArchive, workDir string, base map[string]*workerpb.BackupManifestEntry, incremental bool) ([]*workerpb.BackupManifestEntry, int64, int64, string, error) {
	out, err := os.Create(absArchive)
	if err != nil {
		return nil, 0, 0, "", fmt.Errorf("创建归档失败: %w", err)
	}
	sum := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(out, sum))
	tw := tar.NewWriter(gz)

	manifest := []*workerpb.BackupManifestEntry{}
	var packed int64

	walkErr := filepath.Walk(workDir, func(p string, info os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		rel, rerr := filepath.Rel(workDir, p)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		// 排除运行态/锁定文件（session.lock 被运行中的服务端独占锁），否则对运行中实例打包会整体失败。
		if cloneExcluded(rel, backupRuntimeExcludes) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		// 仅备份常规文件；目录由 tar 中文件路径隐式重建，符号链接/设备等跳过。
		if !info.Mode().IsRegular() {
			return nil
		}
		entry := &workerpb.BackupManifestEntry{Path: backupManifestKey(relSlash), Size: info.Size(), ModTime: info.ModTime().Unix()}
		manifest = append(manifest, entry)

		if incremental {
			if prev, ok := base[entry.Path]; ok && prev.Size == entry.Size && prev.ModTime == entry.ModTime {
				return nil // 未变化，增量跳过
			}
		}

		hdr, herr := tar.FileInfoHeader(info, "")
		if herr != nil {
			return herr
		}
		hdr.Name = relSlash
		if !utf8.ValidString(relSlash) {
			// GNU 长文件名扩展按字节记录，避免将任意路径当作 UTF-8 文本处理。
			hdr.Format = tar.FormatGNU
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, ferr := os.Open(p)
		if ferr != nil {
			return ferr
		}
		_, cerr := io.Copy(tw, f)
		_ = f.Close()
		if cerr != nil {
			return cerr
		}
		packed++
		return nil
	})

	// 关闭顺序：tar -> gzip -> file，任一失败都视为归档失败。
	tarErr := tw.Close()
	gzErr := gz.Close()
	closeErr := out.Close()
	if walkErr != nil {
		return nil, 0, 0, "", fmt.Errorf("打包工作目录失败: %w", walkErr)
	}
	if tarErr != nil {
		return nil, 0, 0, "", fmt.Errorf("关闭 tar 失败: %w", tarErr)
	}
	if gzErr != nil {
		return nil, 0, 0, "", fmt.Errorf("关闭 gzip 失败: %w", gzErr)
	}
	if closeErr != nil {
		return nil, 0, 0, "", fmt.Errorf("写入归档失败: %w", closeErr)
	}

	st, err := os.Stat(absArchive)
	if err != nil {
		return nil, 0, 0, "", fmt.Errorf("读取归档大小失败: %w", err)
	}
	return manifest, packed, st.Size(), hex.EncodeToString(sum.Sum(nil)), nil
}

func checksumAt(checksums []string, index int) string {
	if index < len(checksums) {
		return strings.TrimSpace(checksums[index])
	}
	return ""
}

func verifyBackupChecksum(absArchive, expected string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return nil
	}
	got, err := fileSHA256(absArchive)
	if err != nil {
		return fmt.Errorf("读取备份校验和失败: %w", err)
	}
	if !strings.EqualFold(got, expected) {
		return fmt.Errorf("备份校验失败: %s", filepath.Base(absArchive))
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// extractBackupArchive 解压 tar.gz 归档到 workDir（覆盖同名文件），返回写入文件数。
// 防御 zip-slip：拒绝解出到 workDir 之外的条目。
func extractBackupArchive(absArchive, workDir string) (int64, error) {
	return restoreBackupChain([]string{absArchive}, workDir, runtime.GOOS == "windows")
}

// 全量和增量都通过路径预检后才能覆盖工作目录，防止后续条目的文件名
// 在目标系统上无法表示时，早先文件已经被替换。写入时再次执行同一套校验。
func restoreBackupChain(archives []string, workDir string, requireUTF8 bool) (int64, error) {
	for _, archive := range archives {
		if _, err := readBackupArchive(archive, workDir, requireUTF8, nil); err != nil {
			return 0, err
		}
	}
	var restored int64
	for _, archive := range archives {
		n, err := readBackupArchive(archive, workDir, requireUTF8, restoreBackupFile)
		if err != nil {
			return restored, err
		}
		restored += n
	}
	return restored, nil
}

func readBackupArchive(absArchive, workDir string, requireUTF8 bool, write func(string, *tar.Header, io.Reader) error) (int64, error) {
	in, err := os.Open(absArchive)
	if err != nil {
		return 0, fmt.Errorf("打开归档失败: %w", err)
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return 0, fmt.Errorf("解压 gzip 失败: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	absWork, err := filepath.Abs(workDir)
	if err != nil {
		return 0, err
	}

	var n int64
	for {
		hdr, herr := tr.Next()
		if herr == io.EOF {
			break
		}
		if herr != nil {
			return n, fmt.Errorf("读取归档条目失败: %w", herr)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		// Windows 路径转换会替换无效字节，可能错误覆盖另一文件。
		if requireUTF8 && !utf8.ValidString(hdr.Name) {
			return n, errors.New("当前系统无法无损恢复归档中的非 UTF-8 文件名")
		}
		target := filepath.Join(absWork, filepath.FromSlash(hdr.Name))
		if target != absWork && !strings.HasPrefix(target, absWork+string(filepath.Separator)) {
			return n, fmt.Errorf("归档条目越界: %s", hdr.Name)
		}
		if write != nil {
			if err := write(target, hdr, tr); err != nil {
				return n, err
			}
		}
		n++
	}
	return n, nil
}

func restoreBackupFile(target string, hdr *tar.Header, body io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(hdr.Mode)
	if mode == 0 {
		mode = 0o644
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, body)
	return errors.Join(copyErr, f.Close())
}
