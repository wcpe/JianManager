package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	gnet "github.com/shirou/gopsutil/v4/net"
	"gopkg.in/yaml.v3"
)

func (c *overviewComponent) checkPaths(disk bool) {
	if !fileExists(c.ProgramPath) {
		c.Issues = append(c.Issues, "组件程序缺失或不可访问，请检查安装记录和同版修复来源")
	}
	if !overviewReadable(c.ConfigPath, false) {
		c.Issues = append(c.Issues, "配置文件缺失或不可读，请检查配置路径及权限")
	}
	if !overviewReadable(c.LogPath, false) {
		c.Issues = append(c.Issues, "日志尚未生成或不可读，请检查系统服务日志及访问权限")
	}
	if !overviewReadable(c.DataPath, true) {
		c.Issues = append(c.Issues, "数据目录缺失或不可读，请检查数据路径及权限")
	} else if disk {
		var total int64
		err := filepath.WalkDir(c.DataPath, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			total += info.Size()
			return nil
		})
		if err != nil {
			c.Issues = append(c.Issues, "未能完整统计数据目录占用，请检查访问权限")
		} else {
			mb := total / (1024 * 1024)
			c.DiskUsageMB = &mb
		}
	}
}

func overviewReadable(path string, dir bool) bool {
	if rejectInstallLinks(path) != nil {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() != dir || !dir && !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	return f.Close() == nil
}

// 仅在 doctor 中读取受管配置的端口字段，按已验证的服务 PID 查询本机监听表。
// 不发起连接或尝试绑定端口，也不将配置内容、解析错误或其他进程信息输出。
func (c *overviewComponent) checkListeningPorts() {
	if !overviewReadable(c.ConfigPath, false) {
		return
	}
	f, err := os.Open(c.ConfigPath)
	if err != nil {
		c.Issues = append(c.Issues, "无法读取组件监听配置")
		return
	}
	defer f.Close()
	ports, err := overviewConfiguredPorts(f, c.Role)
	if err != nil {
		c.Issues = append(c.Issues, "无法确认组件监听端口，请核对配置")
		return
	}
	conns, err := gnet.ConnectionsPid("tcp", int32(c.PID))
	if err != nil {
		c.Issues = append(c.Issues, "无法读取组件监听信息，请核对系统访问权限")
		return
	}
	c.checkPortOwners(ports, conns)
}

func overviewConfiguredPorts(src io.Reader, role string) ([]uint32, error) {
	type listener struct {
		Port uint16 `yaml:"port"`
	}
	var cfg struct {
		Server listener `yaml:"server"`
		GRPC   listener `yaml:"grpc"`
		WS     listener `yaml:"ws"`
	}
	if err := yaml.NewDecoder(io.LimitReader(src, 1<<20)).Decode(&cfg); err != nil {
		return nil, err
	}
	if role == "worker" && cfg.WS.Port != 0 {
		return []uint32{uint32(cfg.WS.Port)}, nil
	}
	if role == "control-plane" && cfg.Server.Port != 0 && cfg.GRPC.Port != 0 && cfg.Server.Port != cfg.GRPC.Port {
		return []uint32{uint32(cfg.Server.Port), uint32(cfg.GRPC.Port)}, nil
	}
	return nil, fmt.Errorf("监听端口缺失或冲突")
}

func (c *overviewComponent) checkPortOwners(ports []uint32, conns []gnet.ConnectionStat) {
	for _, port := range ports {
		found := false
		for _, conn := range conns {
			if int(conn.Pid) == c.PID && conn.Status == "LISTEN" && conn.Laddr.Port == port {
				found = true
				break
			}
		}
		if !found {
			c.Issues = append(c.Issues, fmt.Sprintf("未能确认服务进程监听 TCP %d，请核对端口和访问权限", port))
		}
	}
}
