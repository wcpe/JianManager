package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	workercfg "github.com/wcpe/JianManager/internal/worker"
	"github.com/wcpe/JianManager/internal/worker/register"
)

// 服务命令行中的配置绝对路径决定节点归属。环境覆盖不能将身份目录或凭据指向另一个节点。
func validateManagedWorkerPaths(path string, cfg *workercfg.Config) error {
	dir := filepath.Dir(path)
	data := filepath.Join(dir, "data")
	if !filepath.IsAbs(path) || cfg.ConfigPath() != path || filepath.Base(path) != "worker.yml" ||
		filepath.Base(filepath.Dir(dir)) != "workers" || filepath.Base(dir) != cfg.Name ||
		os.Getenv(managedsvc.WorkDirEnv) != dir || cfg.DataDir != data ||
		cfg.EnrollTokenFile != filepath.Join(data, "etc", "jmctl-enroll.token") {
		return errors.New("受管节点名称、配置或数据目录与服务目标不一致")
	}
	// 只允许恢复本节点标准数据根下的实例。首次启动时 var/servers 可以尚未创建。
	servers := filepath.Join(data, "var", "servers")
	if (cfg.ServersDir != "" && cfg.ServersDir != servers) || !managedLocalPath(servers, os.ModeDir, true) {
		return errors.New("受管节点实例目录不属于本节点或包含链接")
	}
	// 服务登记核验的是固定的本机程序及其父目录，环境覆盖不得改变实际启动目标。
	if binary := cfg.BotWorker.Normalize().Binary; binary != "" {
		return managedsvc.ValidateBotBinary(binary)
	}
	return nil
}

// 逐级核对，不能只检查最终文件，否则可能经父目录链接访问另一套部署。
func managedLocalPath(path string, kind os.FileMode, allowMissing bool) bool {
	if parent := filepath.Dir(path); parent != path && !managedLocalPath(parent, os.ModeDir, allowMissing) {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil {
		return allowMissing && errors.Is(err, os.ErrNotExist)
	}
	return info.Mode().Type() == kind && !managedReparsePoint(info) && (kind != 0 || info.Size() > 0)
}

// 首注册只读取安装时确认的目标。尚未取得面板回执前不创建持久身份或绑定。
// 从服务指定的配置文件向上定位清单，不从可能受环境覆盖的数据目录反推。
func verifyEnrollmentTarget(cfg *workercfg.Config, binding register.Binding) error {
	dir := filepath.Dir(cfg.ConfigPath())
	root := filepath.Dir(filepath.Dir(dir))
	file := filepath.Join(root, "install.json")
	var manifest struct {
		SchemaVersion int
		InstallRoot   string
		Components    []struct {
			Role, NodeName, ServiceName, InstallPhase                           string
			ConfigPath, DataPath                                                string
			ControlPlaneAddress, TLSMode, TLSServerName, TLSMaterialFingerprint string
			Managed                                                             bool
		}
	}
	invalid := errors.New("首次注册的节点或面板绑定与安装清单不一致，拒绝提交")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return invalid
	}
	buf, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(buf, &manifest) != nil || manifest.SchemaVersion != 1 || manifest.InstallRoot != root {
		return invalid
	}
	mode := "plaintext"
	if binding.TLSEnabled {
		mode = "tls"
	}
	found := false
	for _, c := range manifest.Components {
		if c.Role != "worker" || c.NodeName != cfg.Name {
			continue
		}
		if found || !c.Managed || c.InstallPhase != "pending-enrollment" ||
			c.ServiceName == "" || c.ServiceName != os.Getenv("JIANMANAGER_JMCTL_SERVICE") ||
			c.ConfigPath != "workers/"+cfg.Name+"/worker.yml" || c.DataPath != "workers/"+cfg.Name+"/data" ||
			c.ControlPlaneAddress != binding.ControlPlane || c.TLSMode != mode ||
			c.TLSServerName != binding.ServerName || c.TLSMaterialFingerprint != binding.CAFingerprint {
			return invalid
		}
		found = true
	}
	if !found {
		return invalid
	}
	return nil
}
