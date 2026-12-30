//go:build !linux && !windows

package localipc

import (
	"context"
	"errors"
	"net"
)

var errUnsupportedPlatform = errors.New("当前系统不支持本机管理身份核对")

func platformListen(string) (net.Listener, error) { return nil, errUnsupportedPlatform }

func platformDial(context.Context, string) (net.Conn, int, error) {
	return nil, 0, errUnsupportedPlatform
}

func clientPermission(net.Conn) (Permission, error) { return "", errUnsupportedPlatform }

func processStart(int) (uint64, error) { return 0, errUnsupportedPlatform }
