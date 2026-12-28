package service

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// newSensitiveConfigHarness 建一个带敏感字段声明的 properties 配置文件 + 一个实例作用域。
func newSensitiveConfigHarness(t *testing.T) (*ConfigFileService, model.Instance) {
	t.Helper()
	db := newConfigTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ConfigFile{}, &model.ConfigLayerVersion{}, &model.Instance{}, &model.InstanceGroupNode{}))

	inst := model.Instance{
		UUID: "inst-sensitive", Name: "sensitive-inst",
		Type: model.InstanceTypeGeneric, ProcessType: model.ProcessTypeDirect,
		StartCommand: "noop", Status: model.InstanceStatusStopped, WorkDir: "/srv/sensitive",
	}
	require.NoError(t, db.Create(&inst).Error)

	svc := NewConfigFileService(db)
	file, err := svc.Create(ConfigFileInput{
		Name: "server.properties", Format: string(model.ConfigFormatProperties),
		SensitivePaths: []string{"rcon.password", "token"},
	}, 1)
	require.NoError(t, err)
	require.NotZero(t, file.ID)
	return svc, inst
}

const sensitiveContent = "motd=hello\nrcon.password=test-secret-before\ntoken=abcdef\n"

// TestLayerHistory_MasksSensitiveValues 历史接口不得返回敏感字段原文。
func TestLayerHistory_MasksSensitiveValues(t *testing.T) {
	svc, inst := newSensitiveConfigHarness(t)

	files, _, err := svc.List("", 1, 10)
	require.NoError(t, err)
	require.Len(t, files, 1)
	fileID := files[0].ID

	_, err = svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: sensitiveContent,
	}, 1)
	require.NoError(t, err)

	history, err := svc.LayerHistory(fileID, model.ConfigScopeInstance, inst.ID)
	require.NoError(t, err)
	require.Len(t, history, 1)
	content := history[0].Content

	require.Equal(t, map[string]string{"motd": "hello", "rcon.password": "***", "token": "***"}, parseSimpleProperties(content))

	// 内部链路仍能拿到原文（下发写盘不能写 ***）。
	raw, err := svc.LayerHistoryUnmasked(fileID, model.ConfigScopeInstance, inst.ID)
	require.NoError(t, err)
	require.Equal(t, sensitiveContent, raw[0].Content)
}

// TestSaveLayer_RestoresMaskedPlaceholder 基于遮罩文本保存时，未改动的敏感值不得被写成 ***。
func TestSaveLayer_RestoresMaskedPlaceholder(t *testing.T) {
	svc, inst := newSensitiveConfigHarness(t)
	files, _, err := svc.List("", 1, 10)
	require.NoError(t, err)
	fileID := files[0].ID

	_, err = svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: sensitiveContent,
	}, 1)
	require.NoError(t, err)

	// 模拟用户在遮罩文本上改 motd 后保存（敏感值仍是 ***）。
	masked := "motd=changed\nrcon.password=***\ntoken=***\n"
	_, err = svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: masked,
	}, 1)
	require.NoError(t, err)

	history, err := svc.LayerHistoryUnmasked(fileID, model.ConfigScopeInstance, inst.ID)
	require.NoError(t, err)
	require.Len(t, history, 2)
	latest := history[0].Content
	require.Equal(t, map[string]string{"motd": "changed", "rcon.password": "test-secret-before", "token": "abcdef"}, parseSimpleProperties(latest))
}

// TestSaveLayer_KeepsExplicitNewSecret 用户显式改敏感值时应保留新值。
func TestSaveLayer_KeepsExplicitNewSecret(t *testing.T) {
	svc, inst := newSensitiveConfigHarness(t)
	files, _, err := svc.List("", 1, 10)
	require.NoError(t, err)
	fileID := files[0].ID

	_, err = svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: sensitiveContent,
	}, 1)
	require.NoError(t, err)

	changed := "motd=hello\nrcon.password=test-secret-after\ntoken=abcdef\n"
	_, err = svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: changed,
	}, 1)
	require.NoError(t, err)

	history, err := svc.LayerHistoryUnmasked(fileID, model.ConfigScopeInstance, inst.ID)
	require.NoError(t, err)
	require.Equal(t, changed, history[0].Content)
}

// TestMaskSensitiveInContent_PropertiesAndYAML 遮罩启发式按格式生效。
func TestMaskSensitiveInContent_PropertiesAndYAML(t *testing.T) {
	props := maskSensitiveInContent(string(model.ConfigFormatProperties), "password=abc\nmotd=x\n", []string{"password"})
	require.Equal(t, map[string]string{"password": "***", "motd": "x"}, parseSimpleProperties(props))

	yml := maskSensitiveInContent(string(model.ConfigFormatYAML), "password: abc\nmotd: x\n", []string{"password"})
	require.YAMLEq(t, "password: '***'\nmotd: x\n", yml)
}

// TestSaveLayer_RejectsStaleExpectedHead 乐观并发：基于旧 head 的保存必须被拒，
// 否则两人同时编辑同一层时，后保存者会静默把前者的整层内容覆盖掉。
func TestSaveLayer_RejectsStaleExpectedHead(t *testing.T) {
	svc, inst := newSensitiveConfigHarness(t)

	files, _, err := svc.List("", 1, 10)
	require.NoError(t, err)
	require.Len(t, files, 1)
	fileID := files[0].ID

	v1, err := svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: "motd=v1\n",
	}, 1)
	require.NoError(t, err)

	// A 与 B 都基于 v1 编辑；A 先保存成功。
	v2, err := svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: "motd=v2\n",
		ExpectedHeadVersionID: v1.ID,
	}, 1)
	require.NoError(t, err)
	require.Equal(t, 2, v2.VersionNo)

	// B 带着已被取代的 expectedHead 再存：必须拒，且不生成新版本。
	_, err = svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: "motd=b-wins\n",
		ExpectedHeadVersionID: v1.ID,
	}, 2)
	require.ErrorIs(t, err, ErrConfigLayerConflict)

	history, err := svc.LayerHistory(fileID, model.ConfigScopeInstance, inst.ID)
	require.NoError(t, err)
	require.Len(t, history, 2, "冲突的保存不应写入新版本")
	require.Equal(t, "v2", parseSimpleProperties(history[0].Content)["motd"])
}

// TestSaveLayer_AcceptsMatchingExpectedHead 带着最新 head 的保存照常成功（不误伤正常路径）。
func TestSaveLayer_AcceptsMatchingExpectedHead(t *testing.T) {
	svc, inst := newSensitiveConfigHarness(t)
	files, _, err := svc.List("", 1, 10)
	require.NoError(t, err)
	fileID := files[0].ID

	v1, err := svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: "motd=v1\n",
	}, 1)
	require.NoError(t, err)

	v2, err := svc.SaveLayer(fileID, SaveLayerInput{
		ScopeLevel: string(model.ConfigScopeInstance), ScopeID: inst.ID, Content: "motd=v2\n",
		ExpectedHeadVersionID: v1.ID,
	}, 1)
	require.NoError(t, err)
	require.Equal(t, 2, v2.VersionNo)
}

// TestMaskSensitiveInContent_NestedPaths 点分路径必须命中嵌套结构。
//
// 原实现只把「行里的末段键名」与整条路径比较，`database.password` 配
// `password: xxx` 永远对不上，嵌套凭据就在 LayerHistory/Effective 里明文返回。
func TestMaskSensitiveInContent_NestedPaths(t *testing.T) {
	yml := "server:\n  port: 8080\ndatabase:\n  host: db\n  password: s3cret\n"
	got := maskSensitiveInContent(string(model.ConfigFormatYAML), yml, []string{"database.password"})
	require.YAMLEq(t, "server:\n  port: 8080\ndatabase:\n  host: db\n  password: '***'\n", got)

	js := `{"database":{"host":"db","password":"s3cret"},"motd":"hello"}`
	gotJSON := maskSensitiveInContent(string(model.ConfigFormatJSON), js, []string{"database.password"})
	require.JSONEq(t, `{"database":{"host":"db","password":"***"},"motd":"hello"}`, gotJSON)
}

// TestMaskSensitiveInContent_ArrayIndexPath 数组下标路径也要能定位。
func TestMaskSensitiveInContent_ArrayIndexPath(t *testing.T) {
	js := `{"servers":[{"pass":"a"},{"pass":"b"}]}`
	got := maskSensitiveInContent(string(model.ConfigFormatJSON), js, []string{"servers.1.pass"})
	require.JSONEq(t, `{"servers":[{"pass":"a"},{"pass":"***"}]}`, got)
}

// TestMaskSensitiveInContent_UnparsableFallsBack 解析不了时仍要按末段键名兜底，
// 绝不能因为「解析失败」就当没有敏感项。
func TestMaskSensitiveInContent_UnparsableFallsBack(t *testing.T) {
	broken := "this: [is not\n  valid yaml: json\npassword: s3cret\n"
	got := maskSensitiveInContent(string(model.ConfigFormatYAML), broken, []string{"database.password"})
	require.Equal(t, "this: [is not\n  valid yaml: json\npassword: \"***\"\n", got)
}

// TestRestoreMaskedInContent_NestedPathRoundTrip 嵌套路径「遮罩 → 保存」必须能还原。
//
// mask 改成结构化按路径遮罩后，若 restore 仍按整条路径匹配，嵌套那一行还原不回来，
// 用户保存时真实密码会被 `***` 静默覆盖——这是数据损坏，不是展示问题。
func TestRestoreMaskedInContent_NestedPathRoundTrip(t *testing.T) {
	head := "database:\n  host: db\n  password: s3cret\n"
	masked := maskSensitiveInContent(string(model.ConfigFormatYAML), head, []string{"database.password"})
	require.YAMLEq(t, "database:\n  host: db\n  password: '***'\n", masked)

	restored := restoreMaskedInContent(string(model.ConfigFormatYAML), masked, head, []string{"database.password"})
	require.YAMLEq(t, head, restored)
}
