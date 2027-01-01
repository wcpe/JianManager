package grpc

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"github.com/wcpe/JianManager/internal/platform/localpath"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// A renamed Paperclip can wrap several server families. Prefer embedded
// distribution metadata to a generic bootstrap's class or filename.
func paperclipFamily(file string) string {
	z, e := zip.OpenReader(file)
	if e != nil {
		return ""
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name != "META-INF/versions.list" || f.UncompressedSize64 > 8192 {
			continue
		}
		rc, e := f.Open()
		if e != nil {
			return ""
		}
		raw, e := io.ReadAll(io.LimitReader(rc, 8193))
		rc.Close()
		if e != nil || len(raw) > 8192 {
			return ""
		}
		for _, v := range []string{"folia", "purpur", "paper"} {
			if strings.Contains(strings.ToLower(string(raw)), "/"+v+"-") {
				return v
			}
		}
	}
	return ""
}

var launchVersion = regexp.MustCompile(`^[0-9][A-Za-z0-9_.+-]{0,79}$`)

// Only installed loader argument files are eligible. Never source run scripts
// or import shell flags from the launcher directory.
func loaderCandidate(dir, kind string) *workerpb.ImportJarCandidate {
	vendor, artifact := "net.minecraftforge", "forge"
	if kind == "neoforge" {
		vendor, artifact = "net.neoforged", "neoforge"
	}
	nested := filepath.Join("net", strings.TrimPrefix(vendor, "net."))
	if _, e := os.Lstat(filepath.Join(dir, "libraries", nested, artifact)); e == nil {
		vendor = nested
	}
	base := filepath.Join(dir, "libraries", vendor, artifact)
	if !localpath.Direct(base) {
		return nil
	}
	versions, e := os.ReadDir(base)
	if e != nil || len(versions) > 64 {
		return nil
	}
	name := "unix_args.txt"
	if runtime.GOOS == "windows" {
		name = "win_args.txt"
	}
	var candidate *workerpb.ImportJarCandidate
	for _, v := range versions {
		if !v.IsDir() || !launchVersion.MatchString(v.Name()) {
			continue
		}
		rel := filepath.Join("libraries", vendor, artifact, v.Name(), name)
		data, e := importDocument(dir, rel)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || candidate != nil || len(data) == 0 || !utf8.Valid(data) || strings.ContainsAny(string(data), "\x00\x60$;|&") {
			return nil
		}
		text := strings.ToLower(string(data))
		if !strings.Contains(text, "--launchtarget") || !(strings.Contains(text, "forgeserver") || strings.Contains(text, "neoforgeserver")) || !strings.Contains(text, "libraries/") {
			return nil
		}
		for _, bad := range []string{"-javaagent", "-agentlib", "-agentpath", "-xx:onerror", "-xx:onoutofmemoryerror", "../", "..\\", "@", "-xbootclasspath"} {
			if strings.Contains(text, bad) {
				return nil
			}
		}
		candidate = &workerpb.ImportJarCandidate{Path: filepath.ToSlash(rel), Size: int64(len(data)), MainClassHint: kind, LauncherDigest: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	return candidate
}
