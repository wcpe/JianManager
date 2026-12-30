package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type jmctlExternalEvidence struct {
	Root     string
	Evidence string
}

// discoveryCommand 可由测试替换。生产路径只执行只读系统查询。
var discoveryCommand = func(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}

func jmctlExternalDeploymentEvidence() []jmctlExternalEvidence {
	out := append(jmctlStandardInstallEvidence(), platformDeploymentEvidence()...)
	return dedupeExternalEvidence(out)
}

func jmctlStandardInstallEvidence() []jmctlExternalEvidence {
	var roots []string
	if runtime.GOOS == "windows" {
		for _, key := range []string{"ProgramData", "ProgramFiles", "LocalAppData"} {
			if base := strings.TrimSpace(os.Getenv(key)); base != "" {
				roots = append(roots, filepath.Join(base, "JianManager"), filepath.Join(base, "jianmanager"))
			}
		}
		roots = append(roots, `C:\JianManager`, `C:\jianmanager`)
	} else if runtime.GOOS == "linux" {
		roots = append(roots, "/opt/jianmanager", "/usr/local/jianmanager", "/srv/jianmanager", "/var/lib/jianmanager")
		if home, err := os.UserHomeDir(); err == nil {
			roots = append(roots, filepath.Join(home, ".jianmanager"), filepath.Join(home, "JianManager"))
		}
	}
	out := make([]jmctlExternalEvidence, 0, len(roots))
	for _, root := range roots {
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			out = append(out, jmctlExternalEvidence{Root: filepath.Clean(root), Evidence: "standard-install:" + root})
		}
	}
	return out
}

func windowsServiceRoots(names []string, imagePath func(string) (string, error)) []jmctlExternalEvidence {
	var result []jmctlExternalEvidence
	for _, name := range names {
		// 只读旧版 JianManagerWorker 和本工具 jianmanager-* 等候选的注册路径。
		if !strings.HasPrefix(strings.ToLower(name), "jianmanager") {
			continue
		}
		command, err := imagePath(name)
		if err != nil {
			continue
		}
		if root, ok := jmctlRootFromProgram(parseWindowsServiceProgram(command)); ok {
			result = append(result, jmctlExternalEvidence{Root: root, Evidence: "scm:" + name})
		}
	}
	return result
}

func parseWindowsServiceProgram(value string) string {
	if key, rest, ok := strings.Cut(value, ":"); ok && strings.TrimSpace(key) == "BINARY_PATH_NAME" {
		value = rest
	}
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, `"`) {
		if end := strings.Index(value[1:], `"`); end >= 0 {
			return value[1 : end+1]
		}
	}
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func jmctlSystemdEvidence() []jmctlExternalEvidence {
	return append(systemdScopeEvidence("system"), systemdScopeEvidence("user")...)
}

func systemdScopeEvidence(scope string) []jmctlExternalEvidence {
	out, err := discoveryCommand("systemctl", systemctlArgs(scope, "list-unit-files", "--type=service", "--no-pager", "--no-legend")...)
	if err != nil {
		return nil
	}
	prefix := "systemd:"
	if scope == "user" {
		prefix = "systemd-user:"
	}
	var result []jmctlExternalEvidence
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "jianmanager") {
			continue
		}
		unit := strings.TrimSuffix(fields[0], ".service")
		show, showErr := discoveryCommand("systemctl", systemctlArgs(scope, "show", unit, "--property=ExecStart,WorkingDirectory,FragmentPath", "--no-pager")...)
		if showErr != nil {
			continue
		}
		for _, entry := range strings.Split(string(show), "\n") {
			_, value, ok := strings.Cut(entry, "=")
			if !ok {
				continue
			}
			// systemd 的 ExecStart 通常以 "{ path=/... ; argv[]=..." 返回。
			if _, command, found := strings.Cut(value, "path="); found {
				program, _, _ := strings.Cut(command, " ;")
				value = program
			}
			for _, token := range append([]string{value}, strings.Fields(value)...) {
				if root, ok := jmctlRootFromProgram(strings.Trim(token, `"`)); ok {
					result = append(result, jmctlExternalEvidence{Root: root, Evidence: prefix + unit})
					break
				}
			}
		}
	}
	return result
}

func jmctlLinuxProcessEvidence() []jmctlExternalEvidence {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var result []jmctlExternalEvidence
	for _, entry := range entries {
		if !entry.IsDir() || strings.Trim(entry.Name(), "0123456789") != "" {
			continue
		}
		pidDir := filepath.Join("/proc", entry.Name())
		exe, err := os.Readlink(filepath.Join(pidDir, "exe"))
		if err != nil {
			continue
		}
		base := strings.ToLower(filepath.Base(exe))
		if base != "control-plane" && base != "worker" && base != "control-plane.exe" && base != "worker.exe" {
			continue
		}
		if root, ok := jmctlRootFromProgram(exe); ok {
			result = append(result, jmctlExternalEvidence{Root: root, Evidence: fmt.Sprintf("process:%s:%s", entry.Name(), base)})
		}
	}
	return result
}

func jmctlRootFromProgram(program string) (string, bool) {
	program = strings.Trim(strings.TrimSpace(program), `"`)
	if !filepath.IsAbs(program) {
		return "", false
	}
	dir := filepath.Dir(program)
	var fallback string
	for i := 0; i < 8 && filepath.Dir(dir) != dir; i++ {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			if _, err := os.Stat(filepath.Join(dir, jmctlManifestFile)); err == nil {
				return filepath.Clean(dir), true
			}
			if fallback == "" {
				for _, marker := range []string{"cp", "workers", "etc", "control-plane.yml", "worker.yml", "bin/worker.exe", "bin/worker", "bin/control-plane.exe", "bin/control-plane"} {
					if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
						fallback = filepath.Clean(dir)
						break
					}
				}
			}
		}
		dir = filepath.Dir(dir)
	}
	if fallback == "" && (binaryBase(strings.ToLower(program)) == "worker" || binaryBase(strings.ToLower(program)) == "control-plane") && fileExists(program) {
		fallback = filepath.Dir(program)
	}
	return fallback, fallback != ""
}

func dedupeExternalEvidence(items []jmctlExternalEvidence) []jmctlExternalEvidence {
	seen := map[string]bool{}
	out := make([]jmctlExternalEvidence, 0, len(items))
	for _, item := range items {
		root, err := filepath.Abs(item.Root)
		if err != nil {
			continue
		}
		key := discoveryPathKey(root) + "\x00" + item.Evidence
		if seen[key] {
			continue
		}
		seen[key] = true
		item.Root = filepath.Clean(root)
		out = append(out, item)
	}
	return out
}
