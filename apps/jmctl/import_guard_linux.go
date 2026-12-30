package main

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func checkLegacyServices(root string) error {
	if _, err := os.Stat("/run/systemd/system"); err == nil {
		if err := checkLegacySystemd(root, false); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	bus := filepath.Join("/run/user", strconv.Itoa(os.Geteuid()), "bus")
	if _, err := os.Stat(bus); err == nil || os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		if err := checkLegacySystemd(root, true); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := checkLegacyUserLinks(root, home); err != nil {
		return err
	}
	// sudo 下的 --user 查询不覆盖原安装账号。补查该账号由安装脚本创建的自启链接。
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	owner := info.Sys().(*syscall.Stat_t).Uid
	if int(owner) != os.Geteuid() {
		account, err := user.LookupId(strconv.Itoa(int(owner)))
		if err != nil {
			return fmt.Errorf("无法确认旧目录属主的 systemd 用户服务: %w", err)
		}
		return checkLegacyUserLinks(root, account.HomeDir)
	}
	return nil
}

func checkLegacyUserLinks(root, home string) error {
	dir := filepath.Join(home, ".config", "systemd", "user", "default.target.wants")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".service") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		fi, err := os.Stat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
			return fmt.Errorf("无法核对用户级 systemd 自启服务 %s", e.Name())
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("无法读取用户级 systemd 自启服务 %s: %w", e.Name(), err)
		}
		if legacyRootReferenced(root, string(raw)) {
			return fmt.Errorf("请先以原安装账号安全停止并禁用用户级 systemd 服务 %s", e.Name())
		}
	}
	return nil
}
