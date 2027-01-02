package main

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/pe"
	"errors"
	"fmt"
	"runtime"

	"github.com/wcpe/JianManager/internal/platform/logasset"
)

// Check the target architecture without starting the supplied program.
func checkNativeImage(path, goos string) error {
	const wrong = "安装器与当前平台不匹配"
	switch goos {
	case "linux":
		f, err := elf.Open(path)
		if err != nil {
			return errors.New(wrong)
		}
		defer f.Close()
		if f.Class == elf.ELFCLASS64 && f.Machine == elf.EM_X86_64 && (f.Type == elf.ET_EXEC || f.Type == elf.ET_DYN) {
			return nil
		}
	case "windows":
		f, err := pe.Open(path)
		if err != nil {
			return errors.New(wrong)
		}
		defer f.Close()
		_, ok := f.OptionalHeader.(*pe.OptionalHeader64)
		if ok && f.Machine == pe.IMAGE_FILE_MACHINE_AMD64 && f.Characteristics&pe.IMAGE_FILE_DLL == 0 {
			return nil
		}
	}
	return errors.New(wrong)
}

func verifiedContents() (ArtifactManifest, error) {
	if !hasEmbeddedSource() {
		return ArtifactManifest{}, errors.New("请对完整版或便携安装器使用 --contents")
	}
	in, e := openUpgradeSource(context.Background(), "", "", InstallAll, false)
	if e != nil {
		return ArtifactManifest{}, e
	}
	defer in.cleanup()
	m := in.manifest
	for _, item := range in.artifacts {
		if err := checkNativeImage(item.SourcePath, m.OS); err != nil {
			return ArtifactManifest{}, err
		}
	}
	if len(embeddedLogs) > 0 {
		pkg, ok := logasset.Approved(runtime.GOOS, runtime.GOARCH)
		if !ok || fmt.Sprintf("%x", sha256.Sum256(embeddedLogs)) != pkg.PackageSHA256 {
			return ArtifactManifest{}, errors.New("日志组件摘要或平台不匹配")
		}
		m.Artifacts = append(m.Artifacts, ArtifactEntry{Role: "victoria-logs", OS: m.OS, Arch: m.Arch, Version: logasset.Tag, File: pkg.FileName, Size: int64(len(embeddedLogs)), SHA256: pkg.PackageSHA256})
	}
	return m, nil
}

func printContents(args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
		return errUsage
	}
	m, err := verifiedContents()
	if err != nil {
		return err
	}
	if len(args) > 0 {
		return printJSONValue(m)
	}
	fmt.Printf("JianManager %s · %s/%s\n", m.Version, m.OS, m.Arch)
	for _, a := range m.Artifacts {
		fmt.Printf("%-18s %s · %.1f MiB\n  SHA-256 %s\n", a.File, a.Version, float64(a.Size)/(1<<20), a.SHA256)
	}
	fmt.Println("已校验内嵌组件。控制面内置 Web 管理台。首次安装会在目标机生成身份和密钥。")
	return nil
}
