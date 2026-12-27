// Package runtimescan 扫描节点常见安装路径发现 JDK 运行时候选。
package runtimescan

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/wcpe/JianManager/internal/worker/jdk"
)

const TypeJDK = "jdk"

type Candidate struct {
	Type              string `json:"type"`
	Vendor            string `json:"vendor"`
	Version           string `json:"version"`
	Major             int    `json:"major"`
	Arch              string `json:"arch"`
	Path              string `json:"path"`
	AlreadyRegistered bool   `json:"alreadyRegistered"`
}

type Scanner struct {
	jdkGlobs     []string
	managedRoots []string
	detectJDK    func(dir string) (Candidate, bool)
}

func New(managedRoots []string) *Scanner {
	return &Scanner{
		jdkGlobs:     defaultJDKGlobs(),
		managedRoots: managedRoots,
		detectJDK:    detectJDKAt,
	}
}

func (s *Scanner) Scan(types []string) []Candidate {
	wantJDK := len(types) == 0
	for _, typ := range types {
		if strings.EqualFold(strings.TrimSpace(typ), TypeJDK) {
			wantJDK = true
		}
	}
	if !wantJDK {
		return nil
	}

	seen := map[string]bool{}
	out := make([]Candidate, 0)
	for _, dir := range expandGlobs(s.jdkGlobs) {
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() {
			continue
		}
		candidate, ok := s.detectJDK(dir)
		if !ok || seen[candidate.Path] {
			continue
		}
		seen[candidate.Path] = true
		candidate.AlreadyRegistered = s.underManagedRoot(candidate.Path)
		out = append(out, candidate)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Major != out[j].Major {
			return out[i].Major > out[j].Major
		}
		return out[i].Path < out[j].Path
	})
	return out
}

func (s *Scanner) underManagedRoot(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	for _, root := range s.managedRoots {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(rootAbs, abs)
		if err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return true
		}
	}
	return false
}

func expandGlobs(globs []string) []string {
	out := make([]string, 0)
	for _, glob := range globs {
		matches, err := filepath.Glob(glob)
		if err == nil {
			out = append(out, matches...)
		}
	}
	return out
}

func detectJDKAt(dir string) (Candidate, bool) {
	info, ok := jdk.Detect(dir)
	if !ok {
		return Candidate{}, false
	}
	return Candidate{Type: TypeJDK, Vendor: info.Vendor, Version: info.Version, Major: info.MajorVersion, Arch: info.Arch, Path: info.Path}, true
}

func defaultJDKGlobs() []string {
	if runtime.GOOS == "windows" {
		programFiles := os.Getenv("ProgramFiles")
		if programFiles == "" {
			programFiles = `C:\Program Files`
		}
		return []string{
			filepath.Join(programFiles, "Java", "*"),
			filepath.Join(programFiles, "Eclipse Adoptium", "*"),
			filepath.Join(programFiles, "Microsoft", "jdk*"),
		}
	}
	globs := []string{"/usr/lib/jvm/*", "/opt/java*", "/opt/jdk*"}
	if home, err := os.UserHomeDir(); err == nil {
		globs = append(globs, filepath.Join(home, ".sdkman", "candidates", "java", "*"))
	}
	return globs
}
