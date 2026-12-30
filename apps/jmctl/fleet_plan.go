package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

// 计划绑定每一项，包括预览时“保持原状”的服务。不得用显示文本或运行时长做比较。
type fleetObservation struct {
	Running    bool
	PID        int
	Generation uint64
}

func (o fleetObservation) matches(st serviceStatus) bool {
	return o.Running == st.Running && (!st.Running || o.PID == st.PID)
}

func observeFleetService(ctx context.Context, t componentTarget, st serviceStatus) (fleetObservation, error) {
	o := fleetObservation{Running: st.Running, PID: st.PID}
	if !st.Running {
		return o, nil
	}
	var status struct{ Role string }
	gen, err := callComponentIPC(ctx, t, st.PID, 0, "status", nil, &status)
	if err != nil || st.PID <= 0 || gen == 0 || status.Role != t.Role {
		return o, fmt.Errorf("%w: 无法核实 %s 的运行代次", errRefused, t.Component.ServiceName)
	}
	o.Generation = gen
	return o, nil
}

func (o fleetObservation) check(ctx context.Context, t componentTarget, st serviceStatus) error {
	if o.matches(st) {
		live, err := observeFleetService(ctx, t, st)
		if err != nil {
			return err
		}
		if o.Generation == live.Generation {
			return nil
		}
	}
	return fmt.Errorf("%w: %s 进程已变化，请重新预览", errRefused, t.Component.ServiceName)
}

func fleetFingerprint(action string, m *jmctlManifest, items []deploymentOperation) string {
	type target struct {
		Role, Name, Unit, Phase, Impact string
		Observation                     fleetObservation
		AutoStart                       bool
	}
	var entries []target
	for _, item := range items {
		c := item.target.Component
		e := target{Role: item.Role, Name: item.Node, Unit: c.ServiceName, Phase: c.InstallPhase, Observation: item.observed, AutoStart: c.AutoStart}
		if item.Impact != nil {
			e.Impact = item.Impact.Fingerprint
		}
		entries = append(entries, e)
	}
	data, _ := json.Marshal([]any{m.DeploymentID, m.Revision, action, entries})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
