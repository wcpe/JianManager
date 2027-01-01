package service

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestMaintenanceRequiresLiveArtifactIdentity(t *testing.T) {
	j := &DeskJar{Plugin: "demo", Version: "1.0", SHA256: strings.Repeat("a", 64)}
	live := pluginReceipt{Name: j.Plugin, Version: j.Version, Enabled: true, SHA256: j.SHA256}
	files := []deskFile{{After: deskValue{Jar: j}}}
	require.NoError(t, verifyLoaded(files, []pluginReceipt{live}))
	for _, edit := range []func(*pluginReceipt){
		func(v *pluginReceipt) { v.SHA256 = strings.Repeat("b", 64) },
		func(v *pluginReceipt) { v.Enabled = false },
		func(v *pluginReceipt) { v.Version = "1.1" },
		func(v *pluginReceipt) { v.Name = "other" },
	} {
		v := live
		edit(&v)
		require.Error(t, verifyLoaded(files, []pluginReceipt{v}))
	}
	require.Error(t, verifyLoaded(files, []pluginReceipt{live, live}))
	retired := []deskFile{{Before: deskValue{Jar: j}, After: deskValue{Missing: true}}}
	require.Error(t, verifyLoaded(retired, []pluginReceipt{live}))
	require.NoError(t, verifyLoaded(retired, nil))
}

func TestServiceWindowRetainsOwnershipAfterInterruptedWrite(t *testing.T) {
	desk, _, _ := newDesk(t)
	require.NoError(t, desk.db.AutoMigrate(&model.ServiceWindow{}))
	target, edge := uint(2), uint(8)
	w := model.ServiceWindow{InstanceID: target, GatewayID: edge, HeldTarget: &target, HeldGateway: &edge, Revision: 8, OwnerID: 7, State: "backed_up", Busy: "release"}
	require.NoError(t, desk.db.Create(&w).Error)
	require.NoError(t, desk.Recover())
	var stored model.ServiceWindow
	require.NoError(t, desk.db.First(&stored, w.ID).Error)
	require.Equal(t, "blocked", stored.State)
	require.NotNil(t, stored.HeldGateway)
	require.Empty(t, stored.Busy)
	require.EqualValues(t, 9, stored.Revision)
	require.False(t, allowedWindowStep(stored.State, "open"))
	require.False(t, allowedWindowStep("review", "close"))
	require.False(t, allowedWindowStep("stopped", "finish"))
	require.False(t, allowedWindowStep("backed_up", "cancel"))
	require.False(t, allowedWindowStep("running", "restore"))
	require.True(t, allowedWindowStep("reopened", "finish"))
}

func TestGateOwnershipBoundToCurrentWindow(t *testing.T) {
	w := model.ServiceWindow{ID: 1, InstanceID: 1, GatewayID: 2, TargetBinding: "one", GateBinding: "two", CreatedAt: time.Now()}
	owner := gateOwner(&w)
	w.Revision++
	require.Equal(t, owner, gateOwner(&w))
	w.ID++
	require.NotEqual(t, owner, gateOwner(&w))
}
