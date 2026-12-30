package main

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"
)

// 开发构建及本地自定义版本没有可依赖的正式版顺序，不能据此声称有更新。
func compareReleaseVersions(current, target string) (int, bool) {
	current = strings.TrimPrefix(current, "v")
	target = strings.TrimPrefix(target, "v")
	if !releaseVersionPattern.MatchString(current) || !releaseVersionPattern.MatchString(target) {
		return 0, false
	}
	left, right := strings.Split(current, "."), strings.Split(target, ".")
	for i := range left {
		a, b := strings.TrimLeft(left[i], "0"), strings.TrimLeft(right[i], "0")
		if n := cmp.Compare(len(a), len(b)); n != 0 {
			return n, true
		}
		if n := strings.Compare(a, b); n != 0 {
			return n, true
		}
	}
	return 0, true
}

type checkUpdateResult struct {
	SchemaVersion   int                    `json:"schemaVersion"`
	Operation       string                 `json:"operation"`
	Target          string                 `json:"target"`
	CurrentVersion  string                 `json:"currentVersion"`
	TargetVersion   string                 `json:"targetVersion"`
	SourceType      string                 `json:"sourceType"`
	Source          string                 `json:"source"`
	UpdateAvailable bool                   `json:"updateAvailable"`
	Components      []checkUpdateComponent `json:"components"`
}

type checkUpdateComponent struct {
	Role           string `json:"role"`
	NodeName       string `json:"nodeName,omitempty"`
	CurrentVersion string `json:"currentVersion"`
	Status         string `json:"status"`
}

func runCheckUpdate(args []string) error {
	var selection targetSelection
	var source, requested string
	fs := newFlagSet("check-update")
	bindTargetValue(fs, "dir", "安装根", &selection.root)
	bindTargetValue(fs, "deployment", "部署标识", &selection.deployment)
	bindTargetValue(fs, "source", "制品目录", &source)
	bindTargetValue(fs, "version", "目标版本", &requested)
	asJSON := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return fmt.Errorf("%w: 请核对 check-update 参数", errUsage)
	}
	root, m, err := selection.manifest()
	if err != nil {
		return err
	}
	targets, mode, err := upgradeSelection(root, m, "", "")
	if err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	tool, err := selectManifestComponent(root, m, "jmctl", "")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	input, err := openUpgradeSource(ctx, source, requested, mode, true)
	if err != nil {
		return err
	}
	defer input.cleanup()
	result := checkUpdateResult{
		SchemaVersion: 1, Operation: "check-update", Target: root,
		CurrentVersion: tool.Component.Version, TargetVersion: input.manifest.Version,
		SourceType: input.kind, Source: input.dir,
	}
	switch input.kind {
	case "online":
		result.Source = DefaultReleaseBaseURL + "/download/v" + strings.TrimPrefix(result.TargetVersion, "v")
	case "offline":
		result.Source = "embedded"
	}
	for _, target := range append(targets, tool) {
		c := target.Component
		n, known := compareReleaseVersions(c.Version, result.TargetVersion)
		status := "unknown"
		switch {
		case c.Version == result.TargetVersion || known && n == 0:
			status = "current"
		case known && n < 0:
			status = "upgrade"
			result.UpdateAvailable = true
		case known && n > 0:
			status = "older-target"
		}
		result.Components = append(result.Components, checkUpdateComponent{c.Role, c.NodeName, c.Version, status})
	}
	if *asJSON {
		return printJSONValue(result)
	}
	fmt.Printf("安装目录 %s\n来源 %s (%s)\n目标版本 %s\n", root, result.Source, result.SourceType, result.TargetVersion)
	labels := map[string]string{"current": "版本一致", "upgrade": "有新版本", "older-target": "目标版本较旧", "unknown": "无法比较版本"}
	for _, c := range result.Components {
		name := c.Role
		if c.NodeName != "" {
			name += "/" + c.NodeName
		}
		fmt.Printf("  %s  %s  %s\n", name, c.CurrentVersion, labels[c.Status])
	}
	return nil
}
