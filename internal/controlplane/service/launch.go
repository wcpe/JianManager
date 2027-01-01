package service

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

// LaunchSpec 是 MC 实例的结构化启动规格。
// 由「绑定 JDK + JVM 参数（内存/GC）+ 核心 jar + 额外 args」派生 java 启动命令，
// 取代用户手填的自由文本 start_command（根治 BUG-005 的引号/路径歧义）。
type LaunchSpec struct {
	LauncherDigest string `json:"launcherDigest,omitempty"`
	// MemoryMb 堆内存（同时作为 -Xms 与 -Xmx），<=0 时不注入内存参数。
	MemoryMb int `json:"memoryMb"`
	// JvmArgs 额外 JVM 参数（如 -XX:+UseG1GC），位于内存参数之后、-jar 之前。
	JvmArgs []string `json:"jvmArgs"`
	// CoreJar 工作目录内的核心 jar 文件名（如 paper.jar），相对工作目录。
	// Forge argfile 模式下仅作为兼容元数据保留，不参与 -jar 启动。
	CoreJar string `json:"coreJar"`
	// CoreKind 是核心类型（paper / spongevanilla / spongeforge / bungeecord / waterfall / velocity），
	// 由一键搭建从已解析的核心信息（CoreInfo.Type）填入。
	//
	// 为什么需要它：一键搭建为「结构化启动命令与构建文件名解耦」把核心统一落盘为
	// server.jar（见 provisionCoreJar），jar 文件名因此**不再携带核心类型信息**；
	// 而日志采集规则必须按核心类型选择物理路径。这里把核心类型独立记下来，
	// 使规则推导不再依赖 jar 名这一会丢失信息的字面量。
	//
	// 它不参与落盘文件名与启动命令的派生（deriveStartCommand 只读 CoreJar/JavaArgFiles），
	// 缺失时调用方回退按 jar 名匹配（历史数据，见 deriveLogRuleKey）。
	CoreKind string `json:"coreKind,omitempty"`
	// JavaArgFiles 是传给 java 的 @argfile，相对工作目录，用于现代 Forge run 脚本布局。
	JavaArgFiles []string `json:"javaArgFiles,omitempty"`
	// ExtraArgs 传给服务端的额外参数（`nogui` 已默认附加，无需重复）。
	ExtraArgs []string `json:"extraArgs"`
	// OmitNogui 为 true 时不追加 `nogui`（代理 Velocity/BungeeCord 不接受该参数）。
	OmitNogui bool `json:"omitNogui,omitempty"`
}

// parseLaunchSpec 解析实例存储的 LaunchSpec JSON。空字符串表示「无结构化启动」，
// 返回 (nil, nil)，调用方应回退到自由文本 start_command。
func parseLaunchSpec(raw string) (*LaunchSpec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var spec LaunchSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return nil, fmt.Errorf("解析 launchSpec 失败: %w", err)
	}
	return &spec, nil
}

// deriveStartCommand 由 LaunchSpec 派生 java 启动命令：
//
//	java -Xms<m>M -Xmx<m>M <jvmArgs...> -jar <coreJar> nogui <extraArgs...>
//	java -Xms<m>M -Xmx<m>M <jvmArgs...> @<argfile...> nogui <extraArgs...>
//
// 命令使用 PATH 中的 `java`——Worker 启动时会按实例绑定的 jdk_path 把
// `<jdk>/bin` 接入 PATH（见 process/command.go ComposeEnv），从而选中正确的 JDK，
// 避免在命令里写死跨平台不一致的绝对路径。
func deriveStartCommand(spec *LaunchSpec) (string, error) {
	if spec == nil {
		return "", fmt.Errorf("launchSpec 为空")
	}
	if spec.CoreKind == "bedrock" {
		if spec.CoreJar != "bedrock_server" || !validSum(spec.LauncherDigest) || len(spec.JavaArgFiles)+len(spec.JvmArgs)+len(spec.ExtraArgs) > 0 {
			return "", ErrInvalidLaunchSpec
		}
		return "./bedrock_server", nil
	}
	if strings.TrimSpace(spec.CoreJar) == "" {
		return "", fmt.Errorf("launchSpec 缺少 coreJar")
	}

	parts := []string{"java"}
	if spec.MemoryMb > 0 {
		parts = append(parts, fmt.Sprintf("-Xms%dM", spec.MemoryMb), fmt.Sprintf("-Xmx%dM", spec.MemoryMb))
	}
	for _, a := range spec.JvmArgs {
		if a = strings.TrimSpace(a); a != "" {
			parts = append(parts, a)
		}
	}
	if len(spec.JavaArgFiles) > 0 {
		for _, file := range spec.JavaArgFiles {
			arg, err := javaArgFileToken(file)
			if err != nil {
				return "", err
			}
			parts = append(parts, arg)
		}
	} else {
		parts = append(parts, "-jar", quoteIfSpace(spec.CoreJar))
	}
	if !spec.OmitNogui {
		parts = append(parts, "nogui")
	}
	for _, a := range spec.ExtraArgs {
		if a = strings.TrimSpace(a); a != "" {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " "), nil
}

func javaArgFileToken(file string) (string, error) {
	file = strings.TrimSpace(file)
	if !safeLaunchRelPath(file) {
		return "", fmt.Errorf("非法的 Java argfile 路径: %s", file)
	}
	return "@" + quoteIfSpace(file), nil
}

func safeLaunchRelPath(file string) bool {
	if file == "" || strings.Contains(file, "\\") || strings.Contains(file, ":") || path.IsAbs(file) {
		return false
	}
	for _, r := range file {
		if !safeLaunchPathChar(r) {
			return false
		}
	}
	clean := path.Clean(file)
	return clean == file && clean != "." && !strings.HasPrefix(clean, "../") && clean != ".."
}

func safeLaunchPathChar(r rune) bool {
	return r == '/' || r == '.' || r == '_' || r == '-' ||
		(r >= '0' && r <= '9') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= 'a' && r <= 'z')
}

// quoteIfSpace 当字符串含空白时用双引号包裹，保证 shell 把它当作单个参数。
func quoteIfSpace(s string) string {
	if strings.ContainsAny(s, " \t") {
		return `"` + s + `"`
	}
	return s
}
