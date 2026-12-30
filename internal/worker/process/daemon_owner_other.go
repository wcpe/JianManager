//go:build !windows

package process

import (
	"net"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// Unix 域套接字按实例目录隔离，保留迁移时对原地址的接管语义。
func (d *daemonStrategy) dialControl(addr string) (net.Conn, error) { return daemon.Dial(addr) }
