package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/logasset"
	"github.com/wcpe/JianManager/internal/worker/register"
)

var backupQQKey = regexp.MustCompile("^qq-[a-z0-9_-]+[.]key$")
var probeBackupVolume = checkBackupVolume
var copySnapshotFile = copyBackupFile

func localSnapshotPath(path string) (string, error) {
	if strings.ContainsAny(path, "\r\n\x00") || strings.Contains(path, "://") || strings.HasPrefix(path, "//") || strings.HasPrefix(path, `\\`) {
		return "", errors.New("快照仅支持本机目录")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if err := rejectInstallLinks(abs); err != nil {
		return "", err
	}
	// 输出目录必须是新建的。在创建之前核实最近已存在的父级，创建之后还要复查挂载点。
	existing := abs
	for {
		_, err := os.Lstat(existing)
		if err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if !errors.Is(err, os.ErrNotExist) || parent == existing {
			return "", err
		}
		existing = parent
	}
	if err := probeBackupVolume(existing); err != nil {
		return "", err
	}
	return abs, nil
}

func ensureBackupIndex(index string) error {
	if _, err := localSnapshotPath(filepath.Dir(index)); err != nil {
		return err
	}
	for _, path := range []string{filepath.Dir(index), index} {
		if err := rejectInstallLinks(path); err != nil {
			return err
		}
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			if err := makeInstallPrivateDir(path); err != nil {
				return err
			}
		}
		if err := probeBackupVolume(path); err != nil {
			return err
		}
		if err := checkBackupPrivate(path); err != nil {
			return err
		}
	}
	return nil
}

func readBackupMetadata(path string) ([]byte, error) {
	if err := rejectInstallLinks(path); err != nil {
		return nil, err
	}
	if err := checkBackupPrivate(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return nil, errors.New("快照元数据文件无效")
	}
	return os.ReadFile(path)
}

// 明确列举受管文件。既不遍历业务数据目录，也不以快照清单或 YAML 中的路径决定读写目标。
func (b backupTarget) collect(src, dst string) (map[string]string, error) {
	input, err := os.OpenRoot(src)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	var output *os.Root
	if dst != "" {
		output, err = os.OpenRoot(dst)
		if err != nil {
			return nil, err
		}
		defer output.Close()
	}
	files := map[string]string{}
	for _, t := range b.services {
		c := t.Component
		paths := []string{c.ConfigPath}
		etc := c.DataPath + "/etc/"
		if c.Role == "worker" {
			paths = append(paths, etc+"node-identity.json", etc+"node-binding.json", etc+"import-ca.pem", etc+logArchiveName())
		} else {
			paths = append(paths, etc+"jmctl-jwt.key", etc+"installation.identity", etc+"private-authority.pem", etc+"private-listener.json", etc+"ws-token-secret.key", etc+"client-key-enc.key",
				etc+"import-cert_file.pem", etc+"import-key_file.pem", etc+"local.crt", etc+"local.key", etc+"private-lan.json", etc+"mirror-pull.json", etc+"mirror-pull.key")
			for _, suffix := range []string{"", "-shm", "-wal", "-journal"} {
				paths = append(paths, c.DataPath+"/jianmanager.db"+suffix)
			}
			qq, err := jmctlSafePath(src, etc+"qq")
			if err != nil {
				return nil, err
			}
			entries, err := os.ReadDir(qq)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			for _, e := range entries {
				if backupQQKey.MatchString(e.Name()) {
					paths = append(paths, etc+"qq/"+e.Name())
				}
			}
		}
		for _, rel := range paths {
			digest, err := copySnapshotFile(input, output, rel)
			if err != nil {
				return nil, fmt.Errorf("核对文件 %s 失败: %w", rel, err)
			}
			if digest != "" {
				files[rel] = digest
			}
		}
	}
	return files, nil
}

func copyBackupFile(src, dst *os.Root, rel string) (string, error) {
	if _, err := jmctlSafePath(src.Name(), rel); err != nil {
		return "", err
	}
	name := filepath.FromSlash(rel)
	before, err := src.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !before.Mode().IsRegular() || isInstallLink(before) {
		return "", errors.New("拒绝链接或非普通文件")
	}
	in, err := src.Open(name)
	if err != nil {
		return "", err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !os.SameFile(before, info) {
		return "", errors.New("文件已变化")
	}
	if err := checkBackupHandle(in, info); err != nil {
		return "", err
	}
	h := sha256.New()
	var w io.Writer = h
	var out *os.File
	if dst != nil {
		if err := dst.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return "", err
		}
		out, err = dst.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", err
		}
		w = io.MultiWriter(out, h)
	}
	n, err := io.Copy(w, io.LimitReader(in, info.Size()))
	if out != nil {
		if err == nil {
			err = out.Sync()
		}
		err = errors.Join(err, out.Close())
	}
	if err != nil {
		return "", err
	}
	after, err := src.Lstat(name)
	if err != nil || !os.SameFile(info, after) || info.Size() != n || after.Size() != n || !info.ModTime().Equal(after.ModTime()) {
		return "", errors.New("复制期间文件已变化")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// 只做文件层检查。未首启时可以完全没有主库，但截断的主库或孤立附属文件不能作为恢复来源。
func validateSnapshotSQLite(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
				return errors.New("SQLite 主库缺失，附属文件仍存在或无法核实")
			}
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("SQLite 主库为空或不可读，不能作为恢复来源")
	}
	return nil
}

func (b backupTarget) validateContents(dir string) error {
	for _, t := range b.services {
		c := t.Component
		etc := filepath.Join(dir, c.DataPath, "etc")
		if c.Role == "control-plane" {
			var cfg installCPConfig
			if err := readInstallConfig(dir, c, &cfg); err != nil {
				return err
			}
			data := componentDataRoot(t)
			if cfg.DataDir != data || cfg.Database.Driver != "sqlite" || cfg.Database.DSN != filepath.Join(data, "jianmanager.db") {
				return errors.New("仅支持受管面板的标准 SQLite 路径，外部数据库需单独备份")
			}
			if err := validateSnapshotSQLite(filepath.Join(dir, c.DataPath, "jianmanager.db")); err != nil {
				return err
			}
			key, err := os.ReadFile(filepath.Join(etc, "jmctl-jwt.key"))
			if err != nil || !validInstallJWTKey(key) {
				return errors.New("面板签名密钥缺失或异常")
			}
			// 只映射导入时保存到受管目录的固定文件，不沿 YAML 引用读取外部证书。
			tls := cfg.GRPC.TLS
			certManaged := filepath.IsAbs(tls.CertFile) && sameJmctlPath(tls.CertFile, filepath.Join(data, "etc", "import-cert_file.pem"))
			keyManaged := filepath.IsAbs(tls.KeyFile) && sameJmctlPath(tls.KeyFile, filepath.Join(data, "etc", "import-key_file.pem"))
			if cfg.FirstRun != nil {
				if !tls.Enabled || !sameJmctlPath(tls.CertFile, filepath.Join(data, "etc", "local.crt")) || !sameJmctlPath(tls.KeyFile, filepath.Join(data, "etc", "local.key")) {
					return errors.New("同机 TLS 材料不在安装目录")
				}
				tls.CertFile = filepath.Join(etc, "local.crt")
				tls.KeyFile = filepath.Join(etc, "local.key")
				if _, err := tls.ServerOptions(); err != nil {
					return errors.New("同机 TLS 材料缺失或不匹配")
				}
			}
			if certManaged || keyManaged {
				if !tls.Enabled || !certManaged || !keyManaged {
					return errors.New("面板受管 TLS 证书与私钥需要成对恢复")
				}
				tls.CertFile = filepath.Join(etc, "import-cert_file.pem")
				tls.KeyFile = filepath.Join(etc, "import-key_file.pem")
				if _, err := tls.ServerOptions(); err != nil {
					return errors.New("快照中的面板 TLS 证书或私钥缺失或不匹配")
				}
			}
			continue
		}
		var cfg installWorkerConfig
		if err := readInstallConfig(dir, c, &cfg); err != nil {
			return err
		}
		if cfg.Name != c.NodeName || cfg.DataDir != componentDataRoot(t) || cfg.ControlPlane != c.ControlPlaneAddress ||
			cfg.EnrollTokenFile != filepath.Join(componentDataRoot(t), "etc", "jmctl-enroll.token") ||
			cfg.GRPC.TLS.Enabled != (c.TLSMode == "tls") || cfg.GRPC.TLS.ServerName != c.TLSServerName {
			return errors.New("Worker 配置与受管节点或面板绑定不符")
		}
		if sameJmctlPath(cfg.GRPC.TLS.CAFile, filepath.Join(t.Root, "cp", "data", "etc", "local.crt")) {
			cfg.GRPC.TLS.CAFile = filepath.Join(dir, "cp", "data", "etc", "local.crt")
			if err := validateInstallWorkerBinding(c, cfg); err != nil {
				return errors.New("本机面板证书指纹不匹配")
			}
		}
		if cfg.LogVL != nil && sameJmctlPath(cfg.LogVL.Package, filepath.Join(componentDataRoot(t), "etc", logArchiveName())) {
			sum, _, err := sha256File(filepath.Join(etc, logArchiveName()))
			pkg, ok := logasset.Approved(runtime.GOOS, runtime.GOARCH)
			if err != nil || !ok || sum != pkg.PackageSHA256 {
				return errors.New("受管日志组件未通过校验")
			}
		}
		if filepath.IsAbs(cfg.GRPC.TLS.CAFile) && sameJmctlPath(cfg.GRPC.TLS.CAFile, filepath.Join(componentDataRoot(t), "etc", "import-ca.pem")) {
			cfg.GRPC.TLS.CAFile = filepath.Join(etc, "import-ca.pem")
			if err := validateInstallWorkerBinding(c, cfg); err != nil {
				return fmt.Errorf("Worker %s 快照 CA 缺失、无效或指纹不符", c.NodeName)
			}
		}
		id, idErr := register.LoadIdentity(etc)
		binding, bindErr := register.LoadBinding(etc)
		if idErr != nil || bindErr != nil || (id == nil) != (binding == nil) || (id == nil && c.InstallPhase != "pending-enrollment") {
			return fmt.Errorf("Worker %s 身份或绑定不完整", c.NodeName)
		}
		if id != nil && ((id.NodeName == "" || localImportedName(id.NodeName) != c.NodeName) || binding.ControlPlane != c.ControlPlaneAddress ||
			binding.TLSEnabled != cfg.GRPC.TLS.Enabled || binding.ServerName != c.TLSServerName || binding.CAFingerprint != c.TLSMaterialFingerprint) {
			return fmt.Errorf("Worker %s 身份或绑定与部署不符", c.NodeName)
		}
	}
	return nil
}
