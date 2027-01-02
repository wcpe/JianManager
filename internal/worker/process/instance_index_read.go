package process

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

const maxIndexBytes = 8 << 20

var errInvalidInstanceIndex = errors.New("节点实例清单无效")

// encoding/json 默认接受重复键，并按大小写不敏感的字段匹配覆盖前值。
// 在转换到结构体前按对象层级核对解码后的键，不能让后一个字段覆盖负载证据。
func uniqueJSON(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 32 {
			return false
		}
		token, err := dec.Token()
		if err != nil {
			return false
		}
		marker, nested := token.(json.Delim)
		if !nested {
			// 显式 null 不能降级为省略的历史字段。
			return token != nil
		}
		keys := map[string]bool{}
		for dec.More() {
			if marker == '{' {
				field, err := dec.Token()
				name, ok := field.(string)
				if err != nil || !ok {
					return false
				}
				name = strings.ToUpper(name)
				if keys[name] {
					return false
				}
				keys[name] = true
			}
			if !value(depth + 1) {
				return false
			}
		}
		_, err = dec.Token()
		return err == nil
	}
	if !value(0) {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

// DecodeInstanceIndex 统一校验在线停机、升级、离线检查和列表所读的快照。
// 只有导入旧数据时允许没有标识、没有启动类型且已结束的历史记录。
func DecodeInstanceIndex(raw []byte, legacyImport bool) (InstanceIndex, error) {
	var idx InstanceIndex
	if len(raw) > maxIndexBytes || !uniqueJSON(raw) || json.Unmarshal(raw, &idx) != nil || idx.Instances == nil {
		return InstanceIndex{}, errInvalidInstanceIndex
	}
	seen := make(map[string]bool, len(idx.Instances))
	for _, inst := range idx.Instances {
		state := InstanceState(strings.ToUpper(inst.State))
		switch state {
		case StateStopped, StateStarting, StateRunning, StateStopping, StateCrashed:
		default:
			return InstanceIndex{}, errInvalidInstanceIndex
		}
		switch ProcessType(inst.ProcessType) {
		case "", ProcessTypeDirect, ProcessTypeDaemon, ProcessTypeRCON, ProcessTypeDocker:
		default:
			return InstanceIndex{}, errInvalidInstanceIndex
		}
		if inst.DockerNeverStarted && (inst.ProcessType != string(ProcessTypeDocker) || inst.PID != 0 || state != StateStopped && state != StateCrashed) {
			return InstanceIndex{}, errInvalidInstanceIndex
		}
		if legacyImport && inst.UUID == "" && inst.ProcessType == "" && (state == StateStopped || state == StateCrashed) {
			continue
		}
		if inst.UUID == "" || strings.TrimSpace(inst.UUID) != inst.UUID || seen[inst.UUID] {
			return InstanceIndex{}, errInvalidInstanceIndex
		}
		seen[inst.UUID] = true
	}
	return idx, nil
}
