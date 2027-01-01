package grpc

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/wcpe/JianManager/proto/workerpb"
	"gopkg.in/yaml.v3"
)

// Only consider bounded, top-level configuration files. A type hint is not
// authorization to run a launcher or copy the detected directory.
func importDocument(dir, name string) ([]byte, error) {
	p := filepath.Join(dir, name)
	info, e := os.Lstat(p)
	if e != nil {
		return nil, e
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, os.ErrInvalid
	}
	f, e := os.Open(p)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil || !os.SameFile(opened, info) {
		return nil, os.ErrInvalid
	}
	b, e := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if len(b) > 1<<20 {
		return nil, os.ErrInvalid
	}
	return b, e
}
func proxyPort(v string) int32 {
	_, p, e := net.SplitHostPort(v)
	if e != nil {
		return 0
	}
	n, e := strconv.ParseUint(p, 10, 16)
	if e != nil {
		return 0
	}
	return int32(n)
}
func detectImportPlatform(dir string, r *workerpb.InspectServerDirResponse) {
	var kind string
	for _, j := range r.Jars {
		if strings.Contains(j.Path, "/") {
			continue
		}
		base := strings.ToLower(filepath.Base(j.Path))
		text := strings.ToLower(j.MainClassHint)
		if family := paperclipFamily(filepath.Join(dir, j.Path)); family != "" {
			if kind == "" || kind == family {
				kind = family
			} else {
				r.Ambiguous = true
			}
			continue
		}
		if strings.HasPrefix(text, "net.md_5.bungee.") && !strings.HasPrefix(base, "waterfall") {
			text = "net.bungeecord.bootstrap"
		}
		if strings.HasPrefix(text, "org.bukkit.craftbukkit.") {
			text = "net.spigot.server"
		}
		for _, v := range []string{"velocity", "waterfall", "bungeecord", "neoforge", "forge", "quilt", "fabric", "folia", "purpur", "paper", "spigot", "vanilla"} {
			if v == "paper" && strings.HasPrefix(text, "io.papermc.paperclip.") || strings.HasPrefix(base, v) || strings.Contains(text, "."+v+".") || v == "vanilla" && strings.HasPrefix(text, "net.minecraft.") {
				if v == "vanilla" && (kind == "fabric" || kind == "quilt") {
					break
				}
				if (v == "fabric" || v == "quilt") && kind == "vanilla" {
					kind = v
					break
				}
				if kind != "" && kind != v {
					kind = "unknown"
				} else {
					kind = v
				}
				break
			}
		}
	}
	for _, name := range []string{"velocity.toml", "config.yml"} {
		b, e := importDocument(dir, name)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			r.Ambiguous = true
			continue
		}
		var bind string
		proxy := "velocity"
		if name == "velocity.toml" {
			var row struct {
				Bind string `toml:"bind"`
			}
			if toml.Unmarshal(b, &row) != nil {
				r.Ambiguous = true
				continue
			}
			bind = row.Bind
		} else {
			var row struct {
				Listeners []struct {
					Host string `yaml:"host"`
				} `yaml:"listeners"`
			}
			if yaml.Unmarshal(b, &row) != nil || len(row.Listeners) == 0 {
				continue
			}
			if len(row.Listeners) != 1 {
				r.Ambiguous = true
				continue
			}
			bind = row.Listeners[0].Host
			proxy = "bungeecord"
			if kind == "waterfall" {
				proxy = kind
			}
		}
		port := proxyPort(bind)
		if port == 0 || r.PropsFound || r.ProxyKind != "" {
			r.Ambiguous = true
			continue
		}
		r.ProxyKind = proxy
		r.ServerPort = port
	}
	if r.ProxyKind != "" {
		if kind != "" && kind != "unknown" && kind != r.ProxyKind && !(kind == "bungeecord" && r.ProxyKind == "waterfall") {
			r.Ambiguous = true
		}
		kind = r.ProxyKind
	} else if kind == "velocity" || kind == "waterfall" || kind == "bungeecord" {
		r.Ambiguous = true
	}
	for _, v := range []string{"bedrock_server", "bedrock_server.exe"} {
		if st, e := os.Lstat(filepath.Join(dir, v)); e == nil && st.Mode().IsRegular() {
			kind = "bedrock"
			r.RequiresLauncher = true
		}
	}
	for _, name := range []string{"net.minecraftforge", "net.neoforged", filepath.Join("net", "minecraftforge"), filepath.Join("net", "neoforged")} {
		artifact := "forge"
		if strings.HasSuffix(name, "neoforged") {
			artifact = "neoforge"
		}
		if st, e := os.Lstat(filepath.Join(dir, "libraries", name, artifact)); e == nil && st.IsDir() {
			if kind == "bedrock" || r.ProxyKind != "" || r.RequiresLauncher {
				r.Ambiguous = true
				continue
			}
			if strings.HasSuffix(name, "neoforged") {
				kind = "neoforge"
			} else {
				kind = "forge"
			}
			r.RequiresLauncher = true
		}
	}
	if r.RequiresLauncher && (kind == "forge" || kind == "neoforge") {
		if launcher := loaderCandidate(dir, kind); launcher != nil && !r.Ambiguous {
			r.Jars = []*workerpb.ImportJarCandidate{launcher}
			r.RequiresLauncher = false
		}
	}
	if kind == "" {
		kind = "unknown"
	}
	if kind == "bedrock" {
		detectBedrock(dir, r)
	}
	r.DetectedPlatform = kind
	if r.ServerPort > 0 && kind != "bedrock" {
		listener, e := net.Listen("tcp", ":"+strconv.Itoa(int(r.ServerPort)))
		if e != nil {
			r.ActiveListener = true
		} else {
			_ = listener.Close()
		}
	}
}

// Read the class header as data; inspection never loads a class or runs a JAR.
func importJavaMinimum(jar, main string) int32 {
	if main == "" || len(main) > 512 {
		return 0
	}
	zr, err := zip.OpenReader(jar)
	if err != nil {
		return 0
	}
	defer zr.Close()
	for _, entry := range zr.File {
		if entry.Name != strings.ReplaceAll(main, ".", "/")+".class" {
			continue
		}
		stream, e := entry.Open()
		if e != nil {
			return 0
		}
		defer stream.Close()
		var header [8]byte
		if _, e = io.ReadFull(stream, header[:]); e != nil || binary.BigEndian.Uint32(header[:]) != 0xcafebabe {
			return 0
		}
		major := int32(binary.BigEndian.Uint16(header[6:]))
		if major > 44 {
			return major - 44
		}
	}
	return 0
}
