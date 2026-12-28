// Command check-openapi 校验对外契约，不连接数据库或启动网络服务。
package main

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"

	"github.com/wcpe/JianManager/internal/controlplane/router"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

type object = map[string]any
type documents map[string]object
type routes map[string]bool

// 每个文件只解析一次。引用在内存中的同一份文档集合里解析。
func load(root fs.FS) (documents, error) {
	docs := documents{}
	err := fs.WalkDir(root, ".", func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || path.Ext(file) != ".yaml" {
			return nil
		}
		body, err := fs.ReadFile(root, file)
		if err != nil {
			return err
		}
		var doc object
		if err := yaml.Unmarshal(body, &doc); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		docs[file] = doc
		return nil
	})
	return docs, err
}

// 查询 JSON Pointer。须先切分，再还原键名中的斜线与波浪号。
func (docs documents) resolve(src, ref string) (any, error) {
	target, fragment, _ := strings.Cut(ref, "#")
	if target == "" {
		target = src
	} else {
		target = path.Join(path.Dir(src), target)
	}
	var node any = docs[target]
	invalid := func() (any, error) { return nil, fmt.Errorf("%s 引用无效: %s", src, ref) }
	if docs[target] == nil {
		return invalid()
	}
	if fragment == "" {
		return node, nil
	}
	if !strings.HasPrefix(fragment, "/") {
		return invalid()
	}
	for _, part := range strings.Split(fragment[1:], "/") {
		key := strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch parent := node.(type) {
		case object:
			v, ok := parent[key]
			if !ok {
				return invalid()
			}
			node = v
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(parent) {
				return invalid()
			}
			node = parent[i]
		default:
			return invalid()
		}
	}
	return node, nil
}

func (docs documents) validateRefs(file string, node any) error {
	switch n := node.(type) {
	case object:
		for key, v := range n {
			if key == "$ref" {
				ref, ok := v.(string)
				if !ok || ref == "" {
					return fmt.Errorf("%s 的 $ref 必须是非空字符串", file)
				}
				if _, err := docs.resolve(file, ref); err != nil {
					return err
				}
			}
			if err := docs.validateRefs(file, v); err != nil {
				return err
			}
		}
	case []any:
		for _, v := range n {
			if err := docs.validateRefs(file, v); err != nil {
				return err
			}
		}
	}
	return nil
}

func routeKey(method, route string) string {
	parts := strings.Split(route, "/")
	for i, s := range parts {
		if strings.HasPrefix(s, ":") || (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) {
			parts[i] = "{}"
		}
	}
	return strings.ToUpper(method) + " " + strings.Join(parts, "/")
}

func (docs documents) declared() (routes, error) {
	for _, name := range slices.Sorted(maps.Keys(docs)) {
		if err := docs.validateRefs(name, docs[name]); err != nil {
			return nil, err
		}
	}
	const entry = "external.yaml"
	paths, _ := docs[entry]["paths"].(object)
	out := routes{}
	for url, v := range paths {
		item, _ := v.(object)
		if ref, ok := item["$ref"].(string); ok {
			resolved, err := docs.resolve(entry, ref)
			if err != nil {
				return nil, err
			}
			item, _ = resolved.(object)
		}
		found := false
		for _, method := range []string{"get", "head", "put", "post", "delete", "options", "patch", "trace"} {
			if _, exists := item[method]; !exists {
				continue
			}
			key := routeKey(method, url)
			if out[key] {
				return nil, fmt.Errorf("重复路由 %s", key)
			}
			found = true
			out[key] = true
		}
		if !found {
			return nil, fmt.Errorf("%s 未声明 HTTP 方法", url)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s 未声明对外路由", entry)
	}
	return out, nil
}

// 使用正式装配入口。两次注册的差集仅包含对外业务事件通道和统计服务，排除内部 JWT 路由。
func registered() routes {
	internal := router.Setup(&router.Services{}, "").Routes()
	services := &router.Services{
		BusinessStream: &service.BusinessStreamService{},
		BusinessCursor: &service.BusinessCursorService{},
		Stats:          &service.StatsService{},
	}
	external := routes{}
	for _, r := range router.Setup(services, "").Routes() {
		external[routeKey(r.Method, strings.TrimPrefix(r.Path, "/api/v1"))] = true
	}
	for _, r := range internal {
		delete(external, routeKey(r.Method, strings.TrimPrefix(r.Path, "/api/v1")))
	}
	return external
}

func check(declared, actual routes) error {
	if maps.Equal(declared, actual) {
		return nil
	}
	difference := func(a, b routes) []string {
		var missing []string
		for _, key := range slices.Sorted(maps.Keys(a)) {
			if !b[key] {
				missing = append(missing, key)
			}
		}
		return missing
	}
	return fmt.Errorf("未实现 %v，未声明 %v", difference(declared, actual), difference(actual, declared))
}

func run(root fs.FS) error {
	docs, err := load(root)
	if err != nil {
		return err
	}
	spec, err := docs.declared()
	if err != nil {
		return err
	}
	if err = check(spec, registered()); err != nil {
		return err
	}
	fmt.Printf("对外契约校验通过，%d 份 YAML 的引用可解析，%d 条路由与 Gin 注册一致\n", len(docs), len(spec))
	return nil
}

func main() {
	gin.SetMode(gin.ReleaseMode)
	if err := run(os.DirFS("docs/openapi")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
