//go:build !linux && !windows && !darwin

package grpc

import "errors"

func renameNoReplace(from, to string) error {
	return errors.New("当前系统不支持原子无覆盖移动")
}
