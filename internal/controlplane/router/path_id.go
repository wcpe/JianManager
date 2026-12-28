package router

import "strconv"

// parseResourceID 只接受能由当前平台 uint 表示的正整数主键。
// 0 在业务层常表示未指定，不应作为有效的资源 ID 下传。
func parseResourceID(raw string) (uint64, error) {
	id, err := strconv.ParseUint(raw, 10, strconv.IntSize)
	if err != nil {
		return 0, err
	}
	if id == 0 {
		return 0, strconv.ErrRange
	}
	return id, nil
}
