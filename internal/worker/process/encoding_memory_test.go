package process

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEncodingMemoryKeyUsesJarBasename(t *testing.T) {
	require.Equal(t, "minecraft_java|daemon|paper-1.20.4.jar",
		encodingMemoryKey("minecraft_java", "daemon", "java -Xmx2G -jar paper-1.20.4.jar nogui"))
	require.Equal(t, "minecraft_java|daemon|paper-1.20.4.jar",
		encodingMemoryKey("minecraft_java", "daemon", "/opt/jdk/bin/java -jar /srv/paper-1.20.4.jar"))
}

func TestEncodingMemoryKeyFallbackFirstToken(t *testing.T) {
	require.Equal(t, "generic|direct|bedrock_server",
		encodingMemoryKey("generic", "direct", "/opt/bds/bedrock_server"))
	require.Equal(t, "|direct|bedrock_server",
		encodingMemoryKey("", "direct", "bedrock_server"))
	// 空命令返回空键：不键控不记忆，避免污染同类型全部实例。
	require.Equal(t, "", encodingMemoryKey("minecraft_java", "daemon", ""))
}

func TestEncodingMemoryPersistAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "etc", "mem.json")
	m := loadEncodingMemory(path)
	require.Equal(t, "", m.lookup("k"))
	m.store("k", "gbk")
	require.Equal(t, "gbk", m.lookup("k"))
	// 重新加载后记忆仍在。
	m2 := loadEncodingMemory(path)
	require.Equal(t, "gbk", m2.lookup("k"))
	// 非法值不写入。
	m2.store("k2", "latin1")
	require.Equal(t, "", m2.lookup("k2"))
}

func TestEncodingMemoryCorruptFileIgnored(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mem.json")
	require.NoError(t, os.WriteFile(path, []byte("{not json"), 0o644))
	m := loadEncodingMemory(path)
	require.Equal(t, "", m.lookup("k"))
	m.store("k", "utf8")
	require.Equal(t, "utf8", loadEncodingMemory(path).lookup("k"))
}

func TestOutputDecoderPinnedGBKDecodesFromFirstByte(t *testing.T) {
	// 显式 gbk：首行单字（自动判定的理论盲区）也必须正确解码——钉死零猜测。
	dec := newOutputDecoderPinned(true)
	out := dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(GBK)
	require.Equal(t, "状\n", string(out))
}

func TestOutputDecoderPinnedUTF8PassesThrough(t *testing.T) {
	dec := newOutputDecoderPinned(false)
	out := dec.Write([]byte("服务器启动\n"))
	require.Equal(t, "服务器启动\n", string(out))
	// 非法字节不得触发任何翻转：钉死 UTF-8 只做净化。
	out2 := dec.Write([]byte{0xff, 'x', '\n'})
	require.NotContains(t, string(out2), "砖", "钉死 UTF-8 不得翻转 GBK")
}

func TestManagerResolveExplicitAndMemory(t *testing.T) {
	m := NewManager(t.TempDir())
	memPath := filepath.Join(t.TempDir(), "mem.json")
	m.SetEncodingMemoryPath(memPath)
	var got []byte
	m.SetOutputHandler(func(id, stream string, data []byte) {
		got = append(got, data...)
	})
	// 显式 gbk：首行单字直接正确。
	m.SetConsoleEncoding("inst-gbk", "gbk", "minecraft_java", "daemon", "java -jar paper.jar")
	out := m.decodeOutput("inst-gbk", "stdout", []byte{0xD7, 0xB4, '\n'})
	require.Equal(t, "状\n", string(out))

	// 记忆命中：预先写入记忆后 auto 实例首行即按记忆解码。
	m.encodingMemory.store(encodingMemoryKey("minecraft_java", "daemon", "java -jar paper.jar"), "gbk")
	m.SetConsoleEncoding("inst-auto", "auto", "minecraft_java", "daemon", "java -jar paper.jar")
	out2 := m.decodeOutput("inst-auto", "stdout", []byte{0xD7, 0xB4, '\n'})
	require.Equal(t, "状\n", string(out2), "记忆命中应首行即正确")
}

func TestManagerMemoryLearnsFromStrongDecision(t *testing.T) {
	m := NewManager(t.TempDir())
	memPath := filepath.Join(t.TempDir(), "mem.json")
	m.SetEncodingMemoryPath(memPath)
	m.SetConsoleEncoding("inst-x", "auto", "minecraft_java", "daemon", "java -jar paper.jar")
	// 多汉字 GBK 行构成强证据 → 锁定 GB → 写入记忆。
	// 加载失败=BC D4 D4 D8 B0 DC(GBK)
	line := []byte{0xBC, 0xD3, 0xD4, 0xD8, 0xB0, 0xDC, '\n'}
	m.decodeOutput("inst-x", "stdout", line)
	require.Equal(t, "gbk", m.encodingMemory.lookup(encodingMemoryKey("minecraft_java", "daemon", "java -jar paper.jar")),
		"强证据判定应写入类型记忆")
}

func TestManagerExplicitConfigTeachesMemory(t *testing.T) {
	m := NewManager(t.TempDir())
	m.SetEncodingMemoryPath(filepath.Join(t.TempDir(), "mem.json"))
	m.SetConsoleEncoding("inst-a", "gbk", "minecraft_java", "daemon", "java -jar paper.jar")
	require.Equal(t, "gbk", m.encodingMemory.lookup(encodingMemoryKey("minecraft_java", "daemon", "java -jar paper.jar")),
		"显式配置应写入类型记忆：一台配置全群受益")
	// auto 不写入。
	m.SetConsoleEncoding("inst-b", "auto", "minecraft_java", "daemon", "java -jar other.jar")
	require.Equal(t, "", m.encodingMemory.lookup(encodingMemoryKey("minecraft_java", "daemon", "java -jar other.jar")))
}

func TestManagerEncodingChangeAppliesNextEpoch(t *testing.T) {
	// 编码变更语义是「对下次启动生效」：运行中改编码不得作用于当前纪元的流。
	m := NewManager(t.TempDir())
	m.SetConsoleEncoding("inst-e", "utf8", "minecraft_java", "daemon", "java -jar paper.jar")
	m.resetOutputDecoder("inst-e") // 首轮启动（纪元边界）
	// 运行中改成 gbk。
	m.SetConsoleEncoding("inst-e", "gbk", "minecraft_java", "daemon", "java -jar paper.jar")
	// 当前纪元新流仍按 utf8 解码：GBK「状」应按 UTF-8 路径处理而非还原成汉字。
	out := m.decodeOutput("inst-e", "stderr", []byte{0xD7, 0xB4, '\n'})
	require.NotEqual(t, "状\n", string(out), "运行中改编码不得作用于当前纪元")
	// 下一轮启动（新纪元）后按 gbk 解码。
	m.resetOutputDecoder("inst-e")
	out2 := m.decodeOutput("inst-e", "stderr", []byte{0xD7, 0xB4, '\n'})
	require.Equal(t, "状\n", string(out2), "新纪元应按改编后的 gbk 解码")
}
