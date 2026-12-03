package process

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 本文件实现控制台编码的**类型记忆**：一类服务器（同类型、同核心）通常共用一种
// 编码，任何一次高置信判定（自动判定/翻转恢复）结论持久化后，下同类型实例
// 首行起即按记忆解码——100+ 服规模下不需要逐实例显式配置。

// encodingMemory 是类型编码记忆的持久化存储（JSON 文件，键=类型|核心文件名）。
//
// 并发约定：内部加锁；写入是罕见事件（每实例每流至多一两次），同步落盘成本可忽略。
type encodingMemory struct {
	mu      sync.Mutex
	path    string
	entries map[string]string
}

// loadEncodingMemory 加载记忆文件；文件不存在或损坏时返回空记忆（不阻断启动）。
func loadEncodingMemory(path string) *encodingMemory {
	m := &encodingMemory{path: path, entries: map[string]string{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return m
	}
	// 损坏文件不致命：忽略内容重新累计，下次写入覆盖。
	_ = json.Unmarshal(data, &m.entries)
	if m.entries == nil {
		m.entries = map[string]string{}
	}
	return m
}

// lookup 查询某类型的记忆编码；未命中返回空串。
func (m *encodingMemory) lookup(key string) string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entries[key]
}

// store 写入一条记忆并落盘。仅接受 utf8/gbk 两个值。
func (m *encodingMemory) store(key, encoding string) {
	if m == nil || key == "" {
		return
	}
	if encoding != "utf8" && encoding != "gbk" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries[key] == encoding {
		return
	}
	m.entries[key] = encoding
	data, err := json.MarshalIndent(m.entries, "", "  ")
	if err != nil {
		return
	}
	if dir := filepath.Dir(m.path); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	// 先写临时文件再改名，避免崩溃留下半截 JSON。
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		_ = os.Rename(tmp, m.path)
	}
}

// encodingMemoryKey 推导实例的类型记忆键：实例类型 + 启动命令核心文件名。
//
// 同类服务器共用编码是用户运维经验（「一类服务器一般都是一个编码不会搞特殊」）；
// 键里带核心文件名避免同类型不同核心（如 paper 与 bungee 混部）互相污染。
// 命令行首 token 为 java 时取其第一个 .jar 参数名，否则取首 token  basename；
// 两者都取不到时退回纯类型键。
func encodingMemoryKey(instanceType, processType, startCommand string) string {
	fields := strings.Fields(startCommand)
	core := ""
	for _, f := range fields {
		if strings.HasSuffix(f, ".jar") {
			core = filepath.Base(f)
			break
		}
	}
	if core == "" && len(fields) > 0 {
		core = filepath.Base(fields[0])
	}
	if core == "" {
		// 无命令可键控时退回纯类型键会污染同类型所有实例——宁可不记忆。
		return ""
	}
	// processType 进键：同一核心在 direct/daemon（Java 命令源头钉 UTF-8）与 docker
	// （镜像入口未经钉码）下编码前提不同，混用一键会把钉死 UTF-8 的结论错发给 docker 实例。
	return instanceType + "|" + processType + "|" + core
}
