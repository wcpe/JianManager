package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	"gopkg.in/yaml.v3"
)

type servicePathCheck func(string, os.FileMode, bool) error

var errServiceBotImage = errors.New("mcbot 程序不可用")
var errServiceWorkerConfig = errors.New("无法确认受管 Worker 的机器人配置")

type servicePathPolicy struct {
	repair  bool              // 同版修复时可补回主程序
	discard bool              // 只丢弃待办记录中的失败版本，禁止启动
	restore map[string]string // 已核验的当前部署快照，相对路径 → SHA-256
	source  string            // 已核验的快照根，仅恢复时可选
}

func (policy servicePathPolicy) includes(root, path string) bool {
	if len(policy.restore) == 0 {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	digest := policy.restore[filepath.ToSlash(rel)]
	return len(digest) == 64 && isLowerHex(digest)
}

func (policy servicePathPolicy) checkFiles(plan ServiceRegistrationPlan, check servicePathCheck) error {
	root, program, config := plan.InstallRoot, plan.ProgramPath, plan.Arguments[0]
	if err := check(jmctlManifestPath(root), 0, false); err != nil {
		return err
	}
	if err := check(config, 0, false); err != nil {
		if !errors.Is(err, os.ErrNotExist) || !policy.includes(root, config) {
			return err
		}
		if err := check(filepath.Dir(config), os.ModeDir, false); err != nil {
			return err
		}
	}
	dir := filepath.Dir(program)
	if err := check(dir, os.ModeDir, false); err != nil {
		// 仅容许既有 versions 下的一个版本子目录整体消失。其上层必须仍存在且可信。
		if !policy.discard || !errors.Is(err, os.ErrNotExist) || !validInstallVersion(filepath.Base(dir)) ||
			filepath.Dir(dir) != filepath.Join(plan.WorkingDirectory, "versions") || filepath.Base(program) != installBinaryName(plan.Role) {
			return err
		}
		if err := check(filepath.Dir(dir), os.ModeDir, false); err != nil {
			return err
		}
	}
	if err := check(program, 0, policy.repair || policy.discard); err != nil {
		return err
	}
	if err := check(filepath.Join(root, "services", plan.ServiceName+".json"), 0, true); err != nil {
		return err
	}
	if plan.Role == "worker" {
		if err := check(filepath.Join(dir, "bin", installBinaryName("jmctl")), 0, true); err != nil {
			return err
		}
	}
	return policy.checkServiceAssets(plan, check)
}

// 单独检查可能已设置独立权限的文件，不能只凭目录的属主和权限推断其内容可信。
func (policy servicePathPolicy) checkServiceAssets(plan ServiceRegistrationPlan, check servicePathCheck) error {
	var data string
	for _, env := range plan.Environment {
		if dir, ok := strings.CutPrefix(env, "JIANMANAGER_DATA_DIR="); ok {
			data = dir
		}
	}
	if data != filepath.Join(plan.WorkingDirectory, "data") {
		return ErrServiceNotManaged
	}
	etc := filepath.Join(data, "etc")
	var names []string
	switch plan.Role {
	case "worker":
		names = []string{"node-identity.json", "node-binding.json", "jmctl-enroll.token", "jmctl-enroll.token.inflight", "import-ca.pem", logArchiveName()}
	case "control-plane":
		names = []string{"jmctl-jwt.key", "installation.identity", "private-authority.pem", "private-listener.json", "ws-token-secret.key", "client-key-enc.key", "import-cert_file.pem", "import-key_file.pem", "local.crt", "local.key", "private-lan.json", "mirror-pull.json", "mirror-pull.key", "local-enroll.json"}
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			if err := check(filepath.Join(data, "jianmanager.db"+suffix), 0, true); err != nil {
				return err
			}
		}
	default:
		return ErrServiceNotManaged
	}
	if err := check(etc, os.ModeDir, false); err != nil {
		covered := false
		for _, name := range names {
			covered = covered || policy.includes(plan.InstallRoot, filepath.Join(etc, name))
		}
		if !errors.Is(err, os.ErrNotExist) || !covered {
			return err
		}
		if err := check(data, os.ModeDir, false); err != nil {
			return err
		}
	}
	for _, name := range names {
		path := filepath.Join(etc, name)
		optional := name != "jmctl-jwt.key" || policy.includes(plan.InstallRoot, path)
		if err := check(path, 0, optional); err != nil {
			return err
		}
		if name == "local.key" || name == "mirror-pull.key" || name == "mirror-pull.json" || name == "local-enroll.json" {
			info, statErr := os.Lstat(path)
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			if statErr != nil || !managedsvc.PrivateInput(path, info) {
				return errors.New("同机安装私有材料的访问权限不符合要求")
			}
		}
	}
	if plan.Role == "worker" {
		return policy.checkServiceBot(plan, check)
	}
	return nil
}

// 注册端只读已核验的受管配置，Worker 启动时再用最终生效的配置核对同一路径。
func (policy servicePathPolicy) workerConfig(plan ServiceRegistrationPlan) ([]byte, error) {
	path := plan.Arguments[0]
	if !policy.includes(plan.InstallRoot, path) {
		return readConfigAdminFile(path)
	}
	// 现有配置可能已截断。前面已验证现有文件类型及权限，这里只从登记快照读取目标引用。
	rel, err := filepath.Rel(plan.InstallRoot, path)
	if err != nil || !filepath.IsAbs(policy.source) {
		return nil, errJmctlManifestUnsafe
	}
	raw, err := readConfigAdminFile(filepath.Join(policy.source, rel))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != policy.restore[filepath.ToSlash(rel)] {
		return nil, errors.New("用于恢复的受管 Worker 配置与登记快照不符")
	}
	return raw, nil
}

func (policy servicePathPolicy) checkServiceBot(plan ServiceRegistrationPlan, check servicePathCheck) error {
	path := filepath.Join(plan.WorkingDirectory, "bin", installBinaryName("mcbot"))
	servers := filepath.Join(plan.WorkingDirectory, "data", "var", "servers")
	if err := check(servers, os.ModeDir, true); err != nil {
		return err
	}
	raw, err := policy.workerConfig(plan)
	if err != nil {
		return err
	}
	var doc yaml.Node
	var cfg struct {
		ServersDir string                  `yaml:"servers_dir"`
		BotWorker  struct{ Binary string } `yaml:"bot_worker"`
	}
	if yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode ||
		!checkConfigKeys(doc.Content[0], 0) || doc.Decode(&cfg) != nil {
		return errServiceWorkerConfig
	}
	if cfg.BotWorker.Binary != "" && cfg.BotWorker.Binary != path {
		return fmt.Errorf("%w: %w: 机器人程序与受管节点目录不符", ErrServiceNotManaged, errServiceWorkerConfig)
	}
	if cfg.ServersDir != "" && cfg.ServersDir != servers {
		return fmt.Errorf("%w: %w: 实例目录与受管节点目录不符", ErrServiceNotManaged, errServiceWorkerConfig)
	}
	// 环境只能选中固定路径。即使配置未显式启用，也不能让已有的不兼容程序通过检查。
	if err := check(path, 0, false); errors.Is(err, os.ErrNotExist) {
		if cfg.BotWorker.Binary == "" {
			return nil
		}
		return fmt.Errorf("%w: %w: %w", ErrServiceNotManaged, errServiceBotImage, err)
	} else if err != nil {
		return err
	}
	if err := validateMcbotImage(path); err != nil {
		return fmt.Errorf("%w: %w: %w", ErrServiceNotManaged, errServiceBotImage, err)
	}
	if runtime.GOOS == "linux" {
		if info, err := os.Lstat(path); err != nil || info.Mode().Perm()&0111 == 0 {
			return fmt.Errorf("%w: %w: 程序不可执行", ErrServiceNotManaged, errServiceBotImage)
		}
	}
	return nil
}
