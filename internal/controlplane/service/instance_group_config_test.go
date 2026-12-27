package service

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestInstanceGroupMergePreservesConfigScope(t *testing.T) {
	db := newConfigLayerTestDB(t)
	inst := seedLayerInstance(t, db, "sample")
	source := seedLayerGroup(t, db, "source", nil)
	target := seedLayerGroup(t, db, "target", nil)
	child := seedLayerGroup(t, db, "child", &source.ID)
	require.NoError(t, db.Create(&model.InstanceGroupMember{GroupID: source.ID, InstanceID: inst.ID}).Error)
	cfg := NewConfigFileService(db)
	file, err := cfg.Create(ConfigFileInput{Name: "server.properties", Format: "properties"}, 1)
	require.NoError(t, err)
	input := SaveLayerInput{ScopeLevel: "group", ScopeID: source.ID, Content: "motd=first\n"}
	_, err = cfg.SaveLayer(file.ID, input, 1)
	require.NoError(t, err)
	before, err := cfg.Effective(file.ID, inst.ID)
	require.NoError(t, err)
	require.Contains(t, before.Content, "first")
	groups := NewInstanceGroupService(db)
	_, err = groups.Merge(source.ID, target.ID)
	require.ErrorIs(t, err, ErrInstanceGroupHasLayers)
	require.NoError(t, db.First(&child, child.ID).Error)
	require.Equal(t, &source.ID, child.ParentID)
	after, err := cfg.Effective(file.ID, inst.ID)
	require.NoError(t, err)
	require.Equal(t, before.Content, after.Content)
	heads, err := cfg.ListLayerHeads(file.ID)
	require.NoError(t, err)
	require.Len(t, heads, 1)
	require.Equal(t, source.Name, heads[0].ScopeName)
	_, err = cfg.SaveLayer(file.ID, input, 1)
	require.NoError(t, err)
	// 逻辑文件进入回收站后仍能恢复，不能断开层的作用域。
	require.NoError(t, cfg.Delete(file.ID))
	_, err = groups.Merge(source.ID, target.ID)
	require.ErrorIs(t, err, ErrInstanceGroupHasLayers)
	require.NoError(t, cfg.Restore(file.ID))
	require.NoError(t, cfg.DeleteLayer(file.ID, model.ConfigScopeGroup, source.ID))
	_, err = groups.Merge(source.ID, target.ID)
	require.NoError(t, err)
	_, err = cfg.SaveLayer(file.ID, input, 1)
	require.ErrorIs(t, err, ErrConfigScopeRefNotFound)
}
