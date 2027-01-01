package service

import (
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// InstanceFilterOptions 仅返回可用于实例搜索的原始值，不携带实例详情。
type InstanceFilterOptions struct {
	EnvOptions []string `json:"envOptions"`
	TagOptions []string `json:"tagOptions"`
}

// 零授权或零结果时也要返回空数组，便于管理台区分旧版接口与真实空集。
func emptyFilterOptions() *InstanceFilterOptions {
	return &InstanceFilterOptions{EnvOptions: []string{}, TagOptions: []string{}}
}

// FilterOptions 与分页计数共用权限及其他筛选条件。每一列候选只忽略该列自身的筛选，
// 选中一个值后仍可直接切换到另一个值。单次顺序读取标签列，不加载整批实例。
func (s *InstanceService) FilterOptions(scope []uint, p InstanceSearchParams) (*InstanceFilterOptions, error) {
	if scope != nil && len(scope) == 0 {
		return emptyFilterOptions(), nil
	}
	env, tag := strings.TrimSpace(p.Env), strings.TrimSpace(p.Tag)
	p.Env, p.Tag = "", ""
	rows, err := s.scopedBase(scope, p).Select("instances.tags").Rows()
	if err != nil {
		return nil, fmt.Errorf("查询实例筛选候选失败: %w", err)
	}
	defer rows.Close()
	envs := make(map[string]struct{})
	tags := make(map[string]struct{})
	for rows.Next() {
		var raw sql.NullString
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("读取实例标签失败: %w", err)
		}
		values := model.ParseTags(raw.String)
		current := model.EnvFromTags(values)
		if current != "" && model.MatchTag(values, tag) {
			envs[current] = struct{}{}
		}
		if env != "" && env != current {
			continue
		}
		for _, value := range values {
			// 旧导入的环境与命名空间仍通过标签原值过滤。
			if strings.HasPrefix(value, model.EnvTagPrefix) || strings.HasPrefix(value, BeaconTagRegionPrefix) || strings.HasPrefix(value, BeaconTagZonePrefix) {
				continue
			}
			tags[value] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历实例标签失败: %w", err)
	}
	options := emptyFilterOptions()
	for value := range envs {
		options.EnvOptions = append(options.EnvOptions, value)
	}
	for value := range tags {
		options.TagOptions = append(options.TagOptions, value)
	}
	slices.Sort(options.EnvOptions)
	slices.Sort(options.TagOptions)
	return options, nil
}

// 分页前按 JSON 数组元素匹配。LIKE 会把候选里的百分号、下划线当作通配符，
// 直接拼接引号又无法处理 JSON 转义。旧记录为空或损坏时按空数组处理。
func filterInstanceTags(q *gorm.DB, env, tag string) *gorm.DB {
	env, tag = strings.TrimSpace(env), strings.TrimSpace(tag)
	if env == "" && tag == "" {
		return q
	}
	const safeTags = `CASE WHEN json_valid(instances.tags) AND substr(trim(instances.tags), 1, 1) = '[' THEN instances.tags ELSE '[]' END`
	// 仅在 MySQL 上显式使用二进制比较，避免默认排序规则合并大小写不同的标签。
	if q.Name() == "mysql" {
		const elements = `JSON_TABLE(` + safeTags + `, '$[*]' COLUMNS (pos FOR ORDINALITY, item TEXT PATH '$')) AS jt`
		if env != "" {
			q = q.Where(`(SELECT CAST(TRIM(SUBSTR(TRIM(jt.item), CASE WHEN LEFT(TRIM(jt.item),4)='env:' THEN 5 ELSE 13 END)) AS BINARY) FROM `+elements+`
				WHERE (CAST(LEFT(TRIM(jt.item),4) AS BINARY)='env:' AND TRIM(SUBSTR(TRIM(jt.item),5))<>'')
				OR (CAST(LEFT(TRIM(jt.item),12) AS BINARY)='environment:' AND TRIM(SUBSTR(TRIM(jt.item),13))<>'')
				ORDER BY CASE WHEN LEFT(TRIM(jt.item),4)='env:' THEN 0 ELSE 1 END, jt.pos LIMIT 1) = ?`, env)
		}
		if tag != "" {
			q = q.Where(`JSON_CONTAINS(`+safeTags+`, JSON_QUOTE(?))`, tag)
		}
		return q
	}
	const elements = `json_each(` + safeTags + `) AS jt`
	if env != "" {
		q = q.Where(`(SELECT trim(substr(trim(jt.value), CASE WHEN substr(trim(jt.value),1,4)='env:' THEN 5 ELSE 13 END)) FROM `+elements+`
			WHERE jt.type='text' AND ((substr(trim(jt.value),1,4)='env:' AND trim(substr(trim(jt.value),5))<>'')
				OR (substr(trim(jt.value),1,12)='environment:' AND trim(substr(trim(jt.value),13))<>''))
				ORDER BY CASE WHEN substr(trim(jt.value),1,4)='env:' THEN 0 ELSE 1 END,jt.key LIMIT 1) = ?`, env)
	}
	if tag != "" {
		q = q.Where(`EXISTS (SELECT 1 FROM `+elements+` WHERE jt.type = 'text' AND trim(jt.value) = ?)`, tag)
	}
	return q
}

// matchWorkspaceKeyword 只查询界面可见的字段，百分号和下划线按字面匹配。
// 用户未获节点读取权限时，不以节点地址或名称作为搜索条件。
func matchWorkspaceKeyword(q *gorm.DB, value string, searchNodes bool) *gorm.DB {
	pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(value)) + "%"
	parts := []string{"LOWER(instances.name) LIKE ? ESCAPE '!'"}
	args := []any{pattern}
	if port, err := strconv.ParseUint(strings.TrimPrefix(value, ":"), 10, 16); err == nil && port > 0 {
		parts = append(parts, "instances.server_port = ?")
		args = append(args, port)
	}
	if searchNodes {
		parts = append(parts, "EXISTS (SELECT 1 FROM nodes n WHERE n.id = instances.node_id AND n.deleted_at IS NULL AND (LOWER(n.name) LIKE ? ESCAPE '!' OR LOWER(n.host) LIKE ? ESCAPE '!'))")
		args = append(args, pattern, pattern)
	}
	const safeTags = `CASE WHEN json_valid(instances.tags) AND substr(trim(instances.tags), 1, 1) = '[' THEN instances.tags ELSE '[]' END`
	if q.Name() == "mysql" {
		parts = append(parts, `EXISTS (SELECT 1 FROM JSON_TABLE(`+safeTags+`, '$[*]' COLUMNS (item TEXT PATH '$')) AS jt WHERE LOWER(jt.item) LIKE ? ESCAPE '!')`)
	} else {
		parts = append(parts, `EXISTS (SELECT 1 FROM json_each(`+safeTags+`) AS jt WHERE jt.type='text' AND LOWER(jt.value) LIKE ? ESCAPE '!')`)
	}
	return q.Where("("+strings.Join(parts, " OR ")+")", append(args, pattern)...)
}
