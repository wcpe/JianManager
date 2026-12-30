package main

import (
	"errors"
	"net"
	"path/filepath"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

func dialInstancePeer(pidDir string, target instanceInfo, _ string) (net.Conn, error) {
	abs, err := filepath.Abs(pidDir)
	if err != nil {
		return nil, err
	}
	root, err := manifestRootFromEntry(daemon.PIDFileName(abs, target.UUID))
	if err != nil {
		return nil, err
	}
	var owner *daemon.PipeOwner
	if root != "" {
		m, err := loadJmctlManifest(root)
		if err != nil {
			return nil, err
		}
		for _, c := range m.Components {
			if c.Role != "worker" {
				continue
			}
			t := componentTarget{Root: root, Role: c.Role, Worker: c.NodeName, Component: c}
			if !sameJmctlPath(filepath.Join(componentDataRoot(t), "var", "servers"), abs) {
				continue
			}
			if owner != nil {
				return nil, errors.New("实例 PID 目录匹配多个 Worker")
			}
			owner = emergencyPipeOwner(m, c)
		}
		if owner == nil {
			return nil, errors.New("实例 PID 目录不属于当前部署的 Worker")
		}
	}
	return daemon.DialWrapperPipe(abs, target.UUID, daemon.PIDRecord{WrapperPID: target.WrapperPID, Generation: target.Generation, WorkDir: target.WorkDir}, owner)
}

func emergencyPipeOwner(m *jmctlManifest, c jmctlManifestComponent) *daemon.PipeOwner {
	owner := &daemon.PipeOwner{Root: m.InstallRoot, NodeName: c.NodeName, Version: c.Version, ProgramPath: c.ProgramPath, SHA256: c.SHA256, Retained: m.RetainedWorkerImages}
	if c.PreviousVersion != nil {
		owner.PreviousVersion, owner.PreviousSHA256 = c.PreviousVersion.Version, c.PreviousVersion.SHA256
	}
	return owner
}
