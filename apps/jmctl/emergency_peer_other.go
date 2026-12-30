//go:build !windows

package main

import (
	"net"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// Unix socket 已通过目标 PID 目录内的路径和连接前后的 PID 记录核对归属。
func dialInstancePeer(_ string, _ instanceInfo, addr string) (net.Conn, error) {
	return daemon.Dial(addr)
}
