package setup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	workercfg "github.com/wcpe/JianManager/internal/worker"
)

const enrollmentFixture = "jmet_should_not_appear"

// TestWriteWorkerYML_Fields 写出字段正确、token 不在文件中，且能被 config.Load 正常解析回。
func TestWriteWorkerYML_Fields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "worker.yml")

	in := &Inputs{
		ControlPlane: "cp-host:9100",
		EnrollToken:  enrollmentFixture,
		NodeName:     "edge-1",
		WSPort:       19102,
		DataDir:      filepath.Join(dir, "mydata"),
	}
	require.NoError(t, WriteWorkerYML(path, in))

	// 用 config.Load 回读，验证字段映射正确（与 viper 解析链一致）。
	cfg, err := workercfg.Load(path)
	require.NoError(t, err)
	assert.Equal(t, "edge-1", cfg.Name)
	assert.Equal(t, "cp-host:9100", cfg.ControlPlane)
	assert.Equal(t, 19102, cfg.WS.Port)
	assert.Equal(t, filepath.Join(dir, "mydata"), cfg.DataDir)
	assert.Equal(t, "info", cfg.Log.Level)
	assert.Equal(t, "json", cfg.Log.Format)
	assert.Empty(t, cfg.EnrollToken, "token 不从 yaml 读出")
}

// 对完整的配置对象断言。未声明的身份字段、旧版 gRPC 端口或多余配置均会失败。
func assertWorkerDocument(t *testing.T, raw []byte, want map[string]any) {
	t.Helper()
	var doc map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	require.Equal(t, want, doc)
}

func TestWorkerYMLProjection(t *testing.T) {
	in := &Inputs{ControlPlane: "cp:9100", NodeName: "edge-1", WSPort: 9102, EnrollToken: enrollmentFixture}
	want := map[string]any{
		"name": in.NodeName, "control_plane": in.ControlPlane,
		"ws":  map[string]any{"port": in.WSPort},
		"log": map[string]any{"level": "info", "format": "json"},
	}
	assertWorkerDocument(t, renderWorkerYML(in), want)
	in.NodeName = "边缘 \"a\"\n第二行\t# detail"
	in.DataDir = "worker\\data"
	in.TLS.Enabled = true
	in.TLS.CAFile = "certs\\root.crt"
	in.TLS.ServerName = "cp.example.test"
	want["name"] = in.NodeName
	want["data_dir"] = in.DataDir
	want["grpc"] = map[string]any{"tls": map[string]any{
		"enabled": true, "ca_file": in.TLS.CAFile, "server_name": in.TLS.ServerName,
	}}
	assertWorkerDocument(t, renderWorkerYML(in), want)
}

// 空名称仍在内存中验证回退逻辑。
func TestWriteWorkerYML_EmptyNameFallsBack(t *testing.T) {
	in := &Inputs{ControlPlane: "cp:9100", WSPort: 9102}
	var doc struct{ Name string }
	require.NoError(t, yaml.Unmarshal(renderWorkerYML(in), &doc))
	require.NotEmpty(t, doc.Name)
}

// TestWriteWorkerYML_Atomic 写出是有效 YAML（原子写无半截内容）。
func TestWriteWorkerYML_Atomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "worker.yml")
	require.NoError(t, WriteWorkerYML(path, &Inputs{ControlPlane: "cp:9100", NodeName: "n", WSPort: 9102}))

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var m map[string]any
	assert.NoError(t, yaml.Unmarshal(raw, &m), "写出应为合法 YAML")

	// 临时文件已清理。
	_, statErr := os.Stat(path + ".tmp")
	assert.True(t, os.IsNotExist(statErr), "临时文件应已 rename 清理")
}
