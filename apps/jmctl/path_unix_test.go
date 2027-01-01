//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersistInstallRootOnUserPathCreatesProfileBlock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, "Jian Manager's", "安装根")

	if err := persistInstallRootOnUserPath(root); err != nil {
		t.Fatalf("persist path: %v", err)
	}

	profilePath := filepath.Join(home, ".profile")
	data, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatalf("read profile: %v", err)
	}
	wantLine := "export PATH='" + strings.ReplaceAll(root, "'", "'\\''") + "':$PATH"
	want := strings.Join([]string{jmctlPathProfileStart, wantLine, jmctlPathProfileEnd, ""}, "\n")
	if string(data) != want {
		t.Fatalf("profile = %q, want %q", string(data), want)
	}
	info, err := os.Stat(profilePath)
	if err != nil {
		t.Fatalf("stat profile: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("profile mode = %o, want 600", got)
	}
}

func TestPersistInstallRootOnUserPathPreservesContentAndIsIdempotent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	profilePath := filepath.Join(home, ".profile")
	oldRoot := filepath.Join(home, "old")
	newRoot := filepath.Join(home, "new")
	initial := "# shell setup\nexport EDITOR=vi\n" + jmctlPathProfileStart + "\nexport PATH='" + oldRoot + "':$PATH\n" + jmctlPathProfileEnd + "\n# keep this\n"
	if err := os.WriteFile(profilePath, []byte(initial), 0o640); err != nil {
		t.Fatalf("write profile: %v", err)
	}

	if err := persistInstallRootOnUserPath(newRoot); err != nil {
		t.Fatalf("persist path: %v", err)
	}
	first, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatalf("read profile: %v", err)
	}
	wantLine := "export PATH='" + newRoot + "':$PATH"
	want := "# shell setup\nexport EDITOR=vi\n" + jmctlPathProfileStart + "\n" + wantLine + "\n" + jmctlPathProfileEnd + "\n# keep this\n"
	if string(first) != want {
		t.Fatalf("profile = %q, want %q", string(first), want)
	}
	info, err := os.Stat(profilePath)
	if err != nil {
		t.Fatalf("stat profile: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Fatalf("profile mode = %o, want 640", got)
	}

	if err := persistInstallRootOnUserPath(newRoot); err != nil {
		t.Fatalf("repeat persist path: %v", err)
	}
	second, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatalf("read repeated profile: %v", err)
	}
	if string(second) != string(first) {
		t.Fatalf("repeated write changed profile: first=%q second=%q", string(first), string(second))
	}
	if leftovers, err := filepath.Glob(filepath.Join(home, ".jmctl-profile-*")); err != nil || len(leftovers) != 0 {
		t.Fatalf("temporary profile files remain: %v %v", leftovers, err)
	}
}

func TestPersistInstallRootOnUserPathRejectsMalformedProfileAndSymlink(t *testing.T) {
	t.Run("malformed block", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		profilePath := filepath.Join(home, ".profile")
		initial := jmctlPathProfileStart + "\nexport PATH='/old':$PATH\n"
		if err := os.WriteFile(profilePath, []byte(initial), 0o600); err != nil {
			t.Fatalf("write profile: %v", err)
		}
		if err := persistInstallRootOnUserPath(filepath.Join(home, "new")); err == nil {
			t.Fatal("malformed profile unexpectedly accepted")
		}
		data, err := os.ReadFile(profilePath)
		if err != nil {
			t.Fatalf("read profile: %v", err)
		}
		if string(data) != initial {
			t.Fatalf("malformed profile changed: %q", string(data))
		}
	})

	t.Run("symlink", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		target := filepath.Join(home, "target")
		if err := os.WriteFile(target, []byte("keep\n"), 0o600); err != nil {
			t.Fatalf("write target: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(home, ".profile")); err != nil {
			t.Fatalf("symlink profile: %v", err)
		}
		if err := persistInstallRootOnUserPath(filepath.Join(home, "new")); err == nil {
			t.Fatal("symlink profile unexpectedly accepted")
		}
		data, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read target: %v", err)
		}
		if string(data) != "keep\n" {
			t.Fatalf("symlink target changed: %q", string(data))
		}
	})
}

func TestPersistInstallRootOnUserPathRejectsControlCharacters(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, root := range []string{"", "   ", "bad:path", "bad\npath", "bad\x00path"} {
		if err := persistInstallRootOnUserPath(root); err == nil {
			t.Fatalf("root %q unexpectedly accepted", root)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".profile")); !os.IsNotExist(err) {
		t.Fatalf("invalid roots created profile, err=%v", err)
	}
}

func TestPersistInstallRootOnUserPathHonorsUserPathLock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	lock := filepath.Join(home, ".jianmanager.path.lock")
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := persistInstallRootOnUserPath(filepath.Join(home, "new")); err == nil {
		t.Fatal("locked PATH unexpectedly accepted")
	}
}
