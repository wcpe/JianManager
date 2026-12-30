//go:build !windows

package main

import (
	"net"
	"os"
)

// Unix socket 已通过目标 PID 目录内的路径和连接前后的 PID 记录核对归属。
func verifyInstancePeer(net.Conn, int, os.FileInfo, string) error { return nil }
